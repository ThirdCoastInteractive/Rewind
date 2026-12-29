package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

const audioEventsPort = "3006"

var audioEventsProcessExited = make(chan struct{}, 1)
var audioEventsRuntimeReady atomic.Bool
var audioEventsRuntimeMu sync.Mutex
var audioEventsProcessStarted bool

// startAudioEvents watches the live model setting and starts the optional local CPU service when enabled.
func startAudioEvents(ctx context.Context) {
	go func() {
		audioEventsRuntimeReady.Store(false)
		var ready, localProcess, dependenciesReady bool
		retryDelay := time.Second
		for ctx.Err() == nil {
			model := strings.ToLower(strings.TrimSpace(runtimecfg.String(ctx, "audio_events.model")))
			if model == audioevents.ModelYAMNet && !ready {
				host := envOr("AUDIO_EVENTS_URL", "http://127.0.0.1:"+audioEventsPort)
				canManage := true
				if localHTTPHost(host) {
					if !dependenciesReady {
						if err := ensureAudioEvents(ctx, envOr("RUNTIME_DIR", defaultRuntimeDir)); err != nil {
							slog.Warn("audio events runtime", "error", err)
							canManage = false
						} else {
							dependenciesReady = true
						}
					}
					if canManage && !localProcess {
						localProcess = maybeStartAudioEvents(ctx)
					}
				}
				if canManage {
					client := audioevents.FromEnv()
					client.URL = strings.TrimRight(host, "/")
					setupCtx, cancel := context.WithTimeout(ctx, 31*time.Minute)
					_, err := client.EnsureReady(setupCtx, audioevents.ModelYAMNet)
					cancel()
					if err != nil {
						slog.Warn("audio events model setup", "error", err)
					} else {
						ready = true
						audioEventsRuntimeReady.Store(true)
						retryDelay = time.Second
						slog.Info("audio events model ready", "model", audioevents.ModelYAMNet)
					}
				}
			}
			wait := 20 * time.Second
			if model == audioevents.ModelYAMNet && !ready {
				wait = retryDelay
				retryDelay *= 2
				if retryDelay > 2*time.Minute {
					retryDelay = 2 * time.Minute
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-audioEventsProcessExited:
				localProcess = false
				ready = false
				audioEventsRuntimeReady.Store(false)
				retryDelay = time.Second
			case <-time.After(wait):
			}
		}
	}()
}

func maybeStartAudioEvents(ctx context.Context) bool {
	audioEventsRuntimeMu.Lock()
	defer audioEventsRuntimeMu.Unlock()
	if audioEventsProcessStarted {
		return true
	}
	host := envOr("AUDIO_EVENTS_URL", "http://127.0.0.1:"+audioEventsPort)
	if !localHTTPHost(host) {
		slog.Info("AUDIO_EVENTS_URL is remote; not starting in-process service", "url", host)
		return true
	}
	cwd := envOr("AUDIO_EVENTS_APP_DIR", "/opt/audio_events")
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		slog.Info("audio events app dir missing; using AUDIO_EVENTS_URL only", "dir", cwd)
		return false
	}
	args := []string{"app:app", "--host", "0.0.0.0", "--port", audioEventsPort, "--workers", "1"}
	python := filepath.Join(envOr("RUNTIME_DIR", defaultRuntimeDir), "audio_events", "bin", "python")
	var cmd *exec.Cmd
	if _, err := os.Stat(python); err == nil {
		cmd = exec.CommandContext(ctx, python, append([]string{"-m", "uvicorn"}, args...)...)
	} else if _, err := exec.LookPath("python3"); err == nil {
		cmd = exec.CommandContext(ctx, "python3", append([]string{"-m", "uvicorn"}, args...)...)
	} else {
		slog.Info("audio events Python runtime not available; using AUDIO_EVENTS_URL only")
		return false
	}
	cmd.Dir = cwd
	cmd.Env = envWithAudioRoot(audioEventsEnvironment(os.Environ()), "AUDIO_EVENTS_AUDIO_ROOT")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		slog.Warn("audio events server not started", "error", err)
		return false
	}
	audioEventsProcessStarted = true
	slog.Info("audio events server started", "cwd", cwd, "listen", host)
	go func() {
		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			slog.Error("audio events server exited", "error", err)
		}
		audioEventsRuntimeMu.Lock()
		audioEventsProcessStarted = false
		audioEventsRuntimeMu.Unlock()
		select {
		case audioEventsProcessExited <- struct{}{}:
		default:
		}
	}()
	return true
}

// audioEventsEnvironment hides host GPUs from the CPU-only sidecar process.
func audioEventsEnvironment(env []string) []string {
	filtered := make([]string, 0, len(env)+1)
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(name, "CUDA_VISIBLE_DEVICES") {
			filtered = append(filtered, entry)
		}
	}
	return append(filtered, "CUDA_VISIBLE_DEVICES=-1")
}

// ensureAudioEvents creates the isolated Python environment only when audio events are enabled.
func ensureAudioEvents(ctx context.Context, dir string) error {
	lock := envOr("AUDIO_EVENTS_LOCK", "/opt/audio_events/requirements.txt")
	raw, err := os.ReadFile(lock)
	if err != nil {
		return fmt.Errorf("audio events requirements: %w", err)
	}
	stamp := fmt.Sprintf("audio-events=%x", sha256.Sum256(raw))
	basePython, _ := exec.LookPath("python3")
	if basePython == "" {
		basePython, _ = exec.LookPath("python")
	}
	return ensureAudioEventsWith(ctx, dir, lock, stamp, basePython, runCmd)
}

const audioEventsImportCheck = "import fastapi, uvicorn, numpy, scipy, tensorflow"

func ensureAudioEventsWith(ctx context.Context, dir, lock, stamp, basePython string, run func(context.Context, string, ...string) error) error {
	venv := filepath.Join(dir, "audio_events")
	python := filepath.Join(venv, "bin", "python")
	pythonExists := false
	importsValid := false
	if _, err := os.Stat(python); err == nil {
		pythonExists = true
		importsValid = run(ctx, python, "-c", audioEventsImportCheck) == nil
		if importsValid && stampOK(dir, "audio_events", stamp) {
			return nil
		}
	}
	if basePython == "" && !pythonExists {
		return fmt.Errorf("python3 not on PATH")
	}
	installCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	if !pythonExists {
		if err := run(installCtx, basePython, "-m", "venv", venv); err != nil {
			return fmt.Errorf("create audio_events venv: %w", err)
		}
	}
	pip := filepath.Join(venv, "bin", "pip")
	if err := run(installCtx, pip, "install", "--no-cache-dir", "-r", lock); err != nil {
		return fmt.Errorf("install audio_events requirements: %w", err)
	}
	if err := run(installCtx, python, "-c", audioEventsImportCheck); err != nil {
		// pip can trust stale .dist-info after an interrupted wheel install. Force
		// reinstall the pinned requirements and their dependencies to repair missing files.
		if repairErr := run(installCtx, pip, "install", "--no-cache-dir", "--force-reinstall", "-r", lock); repairErr != nil {
			return fmt.Errorf("repair audio_events requirements: %w", repairErr)
		}
		if err := run(installCtx, python, "-c", audioEventsImportCheck); err != nil {
			return fmt.Errorf("validate audio_events imports after repair: %w", err)
		}
	}
	return writeStamp(dir, "audio_events", stamp)
}
