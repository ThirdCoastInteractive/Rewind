package main

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"thirdcoast.systems/rewind/internal/imagegen"
)

// startImageGen supervises the plate sidecar when its venv already exists.
// A missing venv logs the install command once. Boot does not pip-install Torch
// and does not download weights.
func startImageGen(ctx context.Context) {
	go superviseImageGen(ctx)
}

func superviseImageGen(ctx context.Context) {
	host := envOr("IMAGEGEN_URL", "http://127.0.0.1:3008")
	if !localHTTPHost(host) {
		slog.Info("IMAGEGEN_URL is remote; using configured service", "url", host)
		return
	}
	python := filepath.Join(envOr("RUNTIME_DIR", defaultRuntimeDir), "imagegen", "bin", "python")
	app := filepath.Join(envOr("IMAGEGEN_APP_DIR", "/opt/imagegen"), "app.py")
	if _, err := os.Stat(python); err != nil {
		slog.Warn("imagegen venv is missing; inference will not install it", "python", python, "install", imagegen.InstallCommand())
		return
	}
	if _, err := os.Stat(app); err != nil {
		slog.Warn("imagegen app is missing", "app", app)
		return
	}
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, python, app)
		cmd.Dir = filepath.Dir(app)
		cmd.Env = os.Environ()
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			slog.Warn("imagegen did not start", "error", err)
		} else if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			slog.Warn("imagegen stopped; restarting", "error", err)
		}
		if ctx.Err() != nil {
			return
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 2*time.Minute {
			backoff *= 2
		}
	}
}
