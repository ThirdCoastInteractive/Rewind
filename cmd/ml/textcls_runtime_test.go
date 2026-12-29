package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureTextclsCreatesVenv(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "requirements.txt")
	contents := []byte("fastapi==0.115.12\nuvicorn==0.34.0\n")
	if err := os.WriteFile(lock, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := "textcls=" + fmtHash(contents) + " onnxruntime==1.20.1"
	venv := filepath.Join(dir, "textcls")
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

	if err := ensureTextclsWith(context.Background(), dir, lock, stamp, "onnxruntime==1.20.1", "python3", run); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(venv, "bin", "python")); err != nil {
		t.Fatalf("venv was not created: %v", err)
	}
	if got, want := calls[0], "python3 -m venv "+venv; got != want {
		t.Fatalf("first setup call = %q, want %q", got, want)
	}
	if !stampOK(dir, "textcls", stamp) {
		t.Fatal("successful setup did not write the runtime stamp")
	}
}

func TestEnsureTextclsKeepsValidStampedRuntime(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "requirements.txt")
	contents := []byte("fastapi==0.115.12\n")
	if err := os.WriteFile(lock, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := "textcls=" + fmtHash(contents) + " onnxruntime==1.20.1"
	python := filepath.Join(dir, "textcls", "bin", "python")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, []byte("existing runtime"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeStamp(dir, "textcls", stamp); err != nil {
		t.Fatal(err)
	}
	var calls []string
	run := func(_ context.Context, name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return nil
	}

	if err := ensureTextclsWith(context.Background(), dir, lock, stamp, "onnxruntime==1.20.1", "python3", run); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(calls, "\n"), python+" -c "+textclsImportCheck; got != want {
		t.Fatalf("calls = %q, want only runtime import validation %q", got, want)
	}
}

func TestEnsureTextclsRepairsBrokenStampedRuntimeInPlace(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "requirements.txt")
	contents := []byte("fastapi==0.115.12\n")
	if err := os.WriteFile(lock, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := "textcls=" + fmtHash(contents) + " onnxruntime==1.20.1"
	venv := filepath.Join(dir, "textcls")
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
	if err := writeStamp(dir, "textcls", stamp); err != nil {
		t.Fatal(err)
	}
	importChecks := 0
	var calls []string
	run := func(_ context.Context, name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name == python && len(args) > 0 && args[0] == "-c" {
			importChecks++
			if importChecks < 3 {
				return errors.New("ModuleNotFoundError: fastapi")
			}
		}
		return nil
	}

	if err := ensureTextclsWith(context.Background(), dir, lock, stamp, "onnxruntime==1.20.1", "python3", run); err != nil {
		t.Fatal(err)
	}
	if importChecks != 3 {
		t.Fatalf("import checks = %d, want precheck, post-install, and post-repair", importChecks)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("existing venv data was removed: %v", err)
	}
	if !stampOK(dir, "textcls", stamp) {
		t.Fatal("valid repaired runtime did not retain its stamp")
	}
	joined := strings.Join(calls, "\n")
	if !strings.Contains(joined, "--force-reinstall") {
		t.Fatalf("repair did not force reinstall packages: %s", joined)
	}
	if strings.Contains(joined, "RemoveAll") {
		t.Fatalf("repair removed the venv: %s", joined)
	}
}

func TestEnsureTextclsDoesNotStampFailedImportRepair(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "requirements.txt")
	contents := []byte("fastapi==0.115.12\n")
	if err := os.WriteFile(lock, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := "textcls=" + fmtHash(contents) + " onnxruntime==1.20.1"
	python := filepath.Join(dir, "textcls", "bin", "python")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, []byte("existing runtime"), 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(_ context.Context, name string, args ...string) error {
		if name == python {
			return errors.New("ModuleNotFoundError: fastapi")
		}
		return nil
	}
	if err := ensureTextclsWith(context.Background(), dir, lock, stamp, "onnxruntime==1.20.1", "python3", run); err == nil {
		t.Fatal("expected import validation failure")
	}
	if stampOK(dir, "textcls", stamp) {
		t.Fatal("failed import repair wrote the runtime stamp")
	}
}
