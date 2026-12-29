package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestEnsureAudioEventsRepairsBrokenStampedRuntime(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "requirements.txt")
	if err := os.WriteFile(lock, []byte("tensorflow==2.15.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := "audio-events=" + fmtHash([]byte("tensorflow==2.15.1\n"))
	if err := os.MkdirAll(filepath.Join(dir, "audio_events", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	python := filepath.Join(dir, "audio_events", "bin", "python")
	if err := os.WriteFile(python, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeStamp(dir, "audio_events", stamp); err != nil {
		t.Fatal(err)
	}
	var calls []string
	imports := 0
	run := func(_ context.Context, name string, args ...string) error {
		call := name + " " + strings.Join(args, " ")
		calls = append(calls, call)
		if name == python {
			imports++
			if imports == 1 || imports == 2 {
				return errors.New("ModuleNotFoundError: tensorflow._api")
			}
			return nil
		}
		if strings.Contains(call, "--force-reinstall") {
			if !stampOK(dir, "audio_events", stamp) {
				t.Errorf("stamp changed before import repair was validated")
			}
			return nil
		}
		return nil
	}

	if err := ensureAudioEventsWith(t.Context(), dir, lock, stamp, "python3", run); err != nil {
		t.Fatalf("ensureAudioEventsWith: %v", err)
	}
	if imports != 3 {
		t.Fatalf("import validation calls = %d, want precheck, post-install, post-repair", imports)
	}
	if !stampOK(dir, "audio_events", stamp) {
		t.Fatal("successful import validation did not write the requirements stamp")
	}
	if !strings.Contains(strings.Join(calls, "\n"), "install --no-cache-dir --force-reinstall -r "+lock) {
		t.Fatalf("repair did not force reinstall requirements: %#v", calls)
	}
}

func TestEnsureAudioEventsInstallsChangedRequirementsBeforeUpdatingStamp(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "requirements.txt")
	contents := []byte("tensorflow==2.15.1\n")
	if err := os.WriteFile(lock, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	wantStamp := "audio-events=" + fmtHash(contents)
	oldStamp := "audio-events=old-lock"
	if err := os.MkdirAll(filepath.Join(dir, "audio_events", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	python := filepath.Join(dir, "audio_events", "bin", "python")
	if err := os.WriteFile(python, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeStamp(dir, "audio_events", oldStamp); err != nil {
		t.Fatal(err)
	}
	var pipArgs []string
	run := func(_ context.Context, name string, args ...string) error {
		if name == python {
			return nil
		}
		pipArgs = append([]string(nil), args...)
		if stampOK(dir, "audio_events", wantStamp) {
			t.Errorf("new stamp written before requirements install and import check")
		}
		return nil
	}
	if err := ensureAudioEventsWith(t.Context(), dir, lock, wantStamp, "python3", run); err != nil {
		t.Fatalf("ensureAudioEventsWith: %v", err)
	}
	if got, want := pipArgs, []string{"install", "--no-cache-dir", "-r", lock}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pip args = %#v, want %#v", got, want)
	}
	if !stampOK(dir, "audio_events", wantStamp) {
		t.Fatal("valid updated runtime did not write new requirements stamp")
	}
}

func TestEnsureAudioEventsDoesNotStampFailedRepair(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "requirements.txt")
	if err := os.WriteFile(lock, []byte("tensorflow==2.15.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantStamp := "audio-events=" + fmtHash([]byte("tensorflow==2.15.1\n"))
	if err := os.MkdirAll(filepath.Join(dir, "audio_events", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	python := filepath.Join(dir, "audio_events", "bin", "python")
	if err := os.WriteFile(python, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(_ context.Context, name string, args ...string) error {
		if name == python {
			return errors.New("ModuleNotFoundError: tensorflow._api")
		}
		if containsArg(args, "--force-reinstall") {
			return errors.New("pip repair failed")
		}
		return nil
	}
	if err := ensureAudioEventsWith(t.Context(), dir, lock, wantStamp, "python3", run); err == nil {
		t.Fatal("expected failed repair error")
	}
	if stampOK(dir, "audio_events", wantStamp) {
		t.Fatal("failed repair wrote requirements stamp")
	}
}

func fmtHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%x", sum)
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

// TestAudioEventsEnvironmentHidesVisibleGPUs ensures the sidecar cannot initialize a host GPU.
func TestAudioEventsEnvironmentHidesVisibleGPUs(t *testing.T) {
	got := audioEventsEnvironment([]string{"PATH=/bin", "CUDA_VISIBLE_DEVICES=0,1", "OTHER=value"})
	cudaVars := 0
	for _, entry := range got {
		if strings.HasPrefix(strings.ToUpper(entry), "CUDA_VISIBLE_DEVICES=") {
			cudaVars++
			if entry != "CUDA_VISIBLE_DEVICES=-1" {
				t.Fatalf("CUDA_VISIBLE_DEVICES = %q, want -1", entry)
			}
		}
	}
	if cudaVars != 1 {
		t.Fatalf("CUDA_VISIBLE_DEVICES entries = %d, want 1", cudaVars)
	}
	if !containsArg(got, "PATH=/bin") || !containsArg(got, "OTHER=value") {
		t.Fatalf("sidecar environment did not preserve other variables: %#v", got)
	}
}
