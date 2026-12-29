package main

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// localOllamaRoot is container-local disk. /runtime is a 9p mount, and Ollama
// 0.33.2 gives llama-server 30s to discover GPUs. Opening the CUDA libraries
// from that mount misses the deadline, so the process pins inference to CPU
// and the context model is killed.
const localOllamaRoot = "/var/tmp/rewind-ollama"

func ollamaServeBinary() string {
	bin := filepath.Join(localOllamaRoot, "bin", "ollama")
	lib := filepath.Join(localOllamaRoot, "lib", "ollama", "cuda_v12")
	if regularFile(bin) && dirExists(lib) {
		return bin
	}
	srcBin, err := exec.LookPath("ollama")
	if err != nil {
		return "ollama"
	}
	srcLib := filepath.Clean(filepath.Join(filepath.Dir(srcBin), "..", "lib", "ollama"))
	if !strings.HasPrefix(srcLib, "/runtime/") || !dirExists(filepath.Join(srcLib, "cuda_v12")) {
		return srcBin
	}
	slog.Info("copying ollama libraries off the runtime mount", "dest", localOllamaRoot)
	if err := copyOllamaLocal(srcBin, srcLib); err != nil {
		slog.Warn("ollama library copy failed", "error", err)
		return srcBin
	}
	if regularFile(bin) && dirExists(lib) {
		return bin
	}
	return srcBin
}

func copyOllamaLocal(srcBin, srcLib string) error {
	if err := os.MkdirAll(filepath.Join(localOllamaRoot, "bin"), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(localOllamaRoot, "lib"), 0o755); err != nil {
		return err
	}
	cmd := exec.Command("cp", "-a", srcBin, filepath.Join(localOllamaRoot, "bin", "ollama"))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("copy ollama binary: %w: %s", err, strings.TrimSpace(string(out)))
	}
	cmd = exec.Command("cp", "-a", srcLib, filepath.Join(localOllamaRoot, "lib")+"/")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("copy ollama libs: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func regularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
