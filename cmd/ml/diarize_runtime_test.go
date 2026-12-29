package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureDiarizeCreatesVenvInsideExistingMountpoint(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "requirements.txt")
	contents := []byte("fastapi==0.115.12\nuvicorn==0.34.0\n")
	if err := os.WriteFile(lock, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	venv := filepath.Join(dir, "diarize")
	if err := os.Mkdir(venv, 0o755); err != nil {
		t.Fatal(err)
	}
	stamp := fmt.Sprintf("diarize=%x device=cuda transformers=%s", fmtHash(contents), diarizeTransformers)
	python := filepath.Join(venv, "bin", "python")
	var calls []string
	run := func(_ context.Context, name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name == "python3" && len(args) == 3 && args[0] == "-m" && args[1] == "venv" {
			if err := os.MkdirAll(filepath.Join(args[2], "bin"), 0o755); err != nil {
				return err
			}
			for _, executable := range []string{"python", "pip"} {
				if err := os.WriteFile(filepath.Join(args[2], "bin", executable), []byte("stub"), 0o700); err != nil {
					return err
				}
			}
		}
		return nil
	}

	if err := ensureDiarizeWith(context.Background(), dir, lock, stamp, "cuda", "python3", run); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(python); err != nil {
		t.Fatalf("venv was not created inside the existing mountpoint: %v", err)
	}
	if got, want := calls[0], "python3 -m venv "+venv; got != want {
		t.Fatalf("first setup call = %q, want %q", got, want)
	}
	if !stampOK(dir, "diarize", stamp) {
		t.Fatal("successful setup did not write the runtime stamp")
	}
}

func TestEnsureDiarizeKeepsValidStampedRuntime(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "requirements.txt")
	contents := []byte("fastapi==0.115.12\nuvicorn==0.34.0\n")
	if err := os.WriteFile(lock, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := fmt.Sprintf("diarize=%x device=cuda transformers=%s", fmtHash(contents), diarizeTransformers)
	python := filepath.Join(dir, "diarize", "bin", "python")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, []byte("existing runtime"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeStamp(dir, "diarize", stamp); err != nil {
		t.Fatal(err)
	}
	var calls []string
	run := func(_ context.Context, name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return nil
	}

	if err := ensureDiarizeWith(context.Background(), dir, lock, stamp, "cuda", "python3", run); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(calls, "\n"), python+" -c "+diarizeImportCheck; got != want {
		t.Fatalf("calls = %q, want only runtime import validation %q", got, want)
	}
}

func TestEnsureDiarizeRepairsBrokenStampedRuntimeInPlace(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "requirements.txt")
	contents := []byte("fastapi==0.115.12\nuvicorn==0.34.0\n")
	if err := os.WriteFile(lock, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := fmt.Sprintf("diarize=%x device=cpu transformers=%s", fmtHash(contents), diarizeTransformers)
	venv := filepath.Join(dir, "diarize")
	python := filepath.Join(venv, "bin", "python")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, []byte("existing runtime"), 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(venv, "keep-existing-data")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeStamp(dir, "diarize", stamp); err != nil {
		t.Fatal(err)
	}
	var calls []string
	importChecks := 0
	run := func(_ context.Context, name string, args ...string) error {
		call := name + " " + strings.Join(args, " ")
		calls = append(calls, call)
		if name == python && len(args) > 0 && args[0] == "-c" {
			importChecks++
			if importChecks < 3 {
				return errors.New("ModuleNotFoundError: torch")
			}
		}
		return nil
	}

	if err := ensureDiarizeWith(context.Background(), dir, lock, stamp, "cpu", "python3", run); err != nil {
		t.Fatal(err)
	}
	if importChecks != 3 {
		t.Fatalf("import checks = %d, want precheck, post-install, and post-repair", importChecks)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("existing venv data was removed: %v", err)
	}
	if !stampOK(dir, "diarize", stamp) {
		t.Fatal("valid repaired runtime did not retain its stamp")
	}
	joined := strings.Join(calls, "\n")
	if !strings.Contains(joined, "--force-reinstall") {
		t.Fatalf("repair did not force reinstall packages: %s", joined)
	}
	if !strings.Contains(joined, "--index-url https://download.pytorch.org/whl/cpu") {
		t.Fatalf("CPU repair lost the CPU wheel index: %s", joined)
	}
}

func TestEnsureDiarizeDoesNotStampFailedImportRepair(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "requirements.txt")
	contents := []byte("fastapi==0.115.12\n")
	if err := os.WriteFile(lock, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := fmt.Sprintf("diarize=%x device=cuda transformers=%s", fmtHash(contents), diarizeTransformers)
	python := filepath.Join(dir, "diarize", "bin", "python")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, []byte("existing runtime"), 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(_ context.Context, name string, args ...string) error {
		if name == python {
			return errors.New("ModuleNotFoundError: torch")
		}
		return nil
	}
	if err := ensureDiarizeWith(context.Background(), dir, lock, stamp, "cuda", "python3", run); err == nil {
		t.Fatal("expected import validation failure")
	}
	if stampOK(dir, "diarize", stamp) {
		t.Fatal("failed import repair wrote the runtime stamp")
	}
}
