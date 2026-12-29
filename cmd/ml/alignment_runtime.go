package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const alignmentInstallTimeout = 60 * time.Minute

func startAlignment(ctx context.Context) {
	go func() {
		host := envOr("ALIGNMENT_URL", "http://127.0.0.1:3007")
		if !localHTTPHost(host) {
			slog.Info("ALIGNMENT_URL is remote; using configured service", "url", host)
			return
		}
		runtimeDir := envOr("RUNTIME_DIR", defaultRuntimeDir)
		appDir := envOr("ALIGNMENT_APP_DIR", "/opt/alignment")
		app := filepath.Join(appDir, "app.py")
		for ctx.Err() == nil {
			if err := ensureAlignment(ctx, runtimeDir); err != nil {
				slog.Warn("alignment runtime unavailable; retrying", "error", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(30 * time.Second):
					continue
				}
			}
			python := filepath.Join(runtimeDir, "alignment", "bin", "python")
			cmd := exec.CommandContext(ctx, python, app, "serve")
			cmd.Dir = appDir
			cmd.Env = os.Environ()
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Start(); err != nil {
				slog.Warn("alignment service did not start", "error", err)
			} else if err := cmd.Wait(); err != nil && ctx.Err() == nil {
				slog.Warn("alignment service stopped; restarting", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
}

func ensureAlignment(ctx context.Context, dir string) error {
	lock := envOr("ALIGNMENT_LOCK", "/opt/alignment/requirements.txt")
	raw, err := os.ReadFile(lock)
	if err != nil {
		return fmt.Errorf("alignment requirements: %w", err)
	}
	stamp := fmt.Sprintf("alignment=%x", sha256.Sum256(raw))
	venv := filepath.Join(dir, "alignment")
	python := filepath.Join(venv, "bin", "python")
	if _, err := os.Stat(python); err == nil {
		if runCmd(ctx, python, "-c", "import whisperx") == nil && stampOK(dir, "alignment", stamp) {
			return nil
		}
	} else {
		basePython, _ := exec.LookPath("python3")
		if basePython == "" {
			basePython, _ = exec.LookPath("python")
		}
		if basePython == "" {
			return fmt.Errorf("python3 not on PATH")
		}
		installCtx, cancel := context.WithTimeout(ctx, alignmentInstallTimeout)
		defer cancel()
		err = runCmd(installCtx, basePython, "-m", "venv", venv)
		cancel()
		if err != nil {
			return fmt.Errorf("create alignment venv: %w", err)
		}
	}
	installCtx, cancel := context.WithTimeout(ctx, alignmentInstallTimeout)
	defer cancel()
	pip := filepath.Join(venv, "bin", "pip")
	if err := runCmd(installCtx, pip, "install", "--no-cache-dir", "-r", lock); err != nil {
		return fmt.Errorf("install alignment requirements: %w", err)
	}
	if err := runCmd(installCtx, python, "-c", "import whisperx"); err != nil {
		return fmt.Errorf("validate alignment imports: %w", err)
	}
	return writeStamp(dir, "alignment", stamp)
}
