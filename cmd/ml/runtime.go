package main

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	defaultRuntimeDir     = "/runtime"
	defaultOllamaVersion  = "0.33.2"
	visionLockFile        = "/opt/vision/requirements.lock"
	textclsLockFile       = "/opt/textcls/requirements.txt"
	diarizeLockFile       = "/opt/diarize/requirements.txt"
	diarizeTransformers   = "https://github.com/huggingface/transformers/archive/8f080cb5aa480f794283c6e8618f917cc9a6506d.tar.gz"
	diarizeInstallTimeout = 60 * time.Minute
	onnxruntimeCPU        = "onnxruntime==1.20.1"
	onnxruntimeGPU        = "onnxruntime-gpu==1.20.2"
	ollamaDownloadTimeout = 30 * time.Minute
	visionDownloadTimeout = 30 * time.Minute
)

func ensureRuntime(ctx context.Context) {
	dir := envOr("RUNTIME_DIR", defaultRuntimeDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		slog.Warn("runtime dir", "dir", dir, "error", err)
		return
	}
	if err := ensureOllama(ctx, dir); err != nil {
		slog.Warn("ollama runtime", "error", err)
	}
	if err := ensureVision(ctx, dir); err != nil {
		slog.Warn("vision runtime", "error", err)
	}
	if err := ensureTextcls(ctx, dir); err != nil {
		slog.Warn("textcls runtime", "error", err)
	}
	configureRuntimePaths(dir)
}

func configureRuntimePaths(dir string) {
	bin := filepath.Join(dir, "bin")
	venvBin := filepath.Join(dir, "vision", "bin")
	textclsBin := filepath.Join(dir, "textcls", "bin")
	os.Setenv("PATH", bin+string(os.PathListSeparator)+venvBin+string(os.PathListSeparator)+textclsBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if lib := filepath.Join(dir, "lib", "ollama"); dirExists(lib) {
		os.Setenv("LD_LIBRARY_PATH", lib+string(os.PathListSeparator)+os.Getenv("LD_LIBRARY_PATH"))
	}
}

func ollamaArchiveURL(version, goos, arch, extra string) string {
	name := fmt.Sprintf("ollama-%s-%s%s.tar.zst", goos, arch, extra)
	return "https://github.com/ollama/ollama/releases/download/v" + version + "/" + name
}

func gpuRuntime() bool {
	runtimeName := strings.ToLower(envOr("ML_RUNTIME", ""))
	device := strings.ToLower(envOr("WHISPER_DEVICE", envOr("VISION_DEVICE", "cpu")))
	return strings.Contains(runtimeName, "cuda") || strings.Contains(runtimeName, "rocm") ||
		device == "cuda" || device == "rocm"
}

func ensureOllama(ctx context.Context, dir string) error {
	version := envOr("OLLAMA_VERSION", defaultOllamaVersion)
	extra := ""
	if strings.Contains(strings.ToLower(envOr("ML_RUNTIME", "")), "rocm") {
		extra = "-rocm"
	}
	stamp := "ollama=" + version + extra
	bin := filepath.Join(dir, "bin", "ollama")
	if stampOK(dir, "ollama", stamp) {
		if _, err := os.Stat(bin); err == nil {
			return nil
		}
	}
	url := ollamaArchiveURL(version, runtime.GOOS, runtime.GOARCH, extra)
	slog.Info("downloading ollama runtime", "url", url, "dest", dir)
	ctx, cancel := context.WithTimeout(ctx, ollamaDownloadTimeout)
	defer cancel()
	tmp := filepath.Join(dir, ".ollama-extract")
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := downloadExtractZst(ctx, url, tmp); err != nil {
		return err
	}
	stripOllamaExtras(filepath.Join(tmp, "lib", "ollama"))
	srcBin := filepath.Join(tmp, "bin", "ollama")
	if _, err := os.Stat(srcBin); err != nil {
		return fmt.Errorf("ollama binary missing after extract: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		return err
	}
	_ = os.Remove(bin)
	if err := os.Rename(srcBin, bin); err != nil {
		return err
	}
	_ = os.Chmod(bin, 0o755)
	if srcLib := filepath.Join(tmp, "lib", "ollama"); dirExists(srcLib) {
		dstLib := filepath.Join(dir, "lib", "ollama")
		_ = os.RemoveAll(dstLib)
		if err := os.MkdirAll(filepath.Dir(dstLib), 0o755); err != nil {
			return err
		}
		if err := os.Rename(srcLib, dstLib); err != nil {
			return err
		}
	}
	return writeStamp(dir, "ollama", stamp)
}

func stripOllamaExtras(lib string) {
	_ = os.RemoveAll(filepath.Join(lib, "mlx_cuda_v13"))
	_ = os.RemoveAll(filepath.Join(lib, "vulkan"))
	if !gpuRuntime() {
		_ = os.RemoveAll(filepath.Join(lib, "cuda_v12"))
		_ = os.RemoveAll(filepath.Join(lib, "cuda_v13"))
		_ = os.RemoveAll(filepath.Join(lib, "rocm"))
		return
	}
	switch strings.ToLower(envOr("OLLAMA_LLM_LIBRARY", "")) {
	case "cuda_v12":
		_ = os.RemoveAll(filepath.Join(lib, "cuda_v13"))
	case "cuda_v13":
		_ = os.RemoveAll(filepath.Join(lib, "cuda_v12"))
	}
}

func skipOllamaExtract(name string) bool {
	n := strings.ToLower(filepath.ToSlash(name))
	if strings.Contains(n, "/mlx_") || strings.Contains(n, "/vulkan") {
		return true
	}
	if !gpuRuntime() && (strings.Contains(n, "/cuda_v") || strings.Contains(n, "/rocm")) {
		return true
	}
	switch strings.ToLower(envOr("OLLAMA_LLM_LIBRARY", "")) {
	case "cuda_v12":
		return strings.Contains(n, "/cuda_v13")
	case "cuda_v13":
		return strings.Contains(n, "/cuda_v12")
	}
	return false
}

func ensureVision(ctx context.Context, dir string) error {
	lock := envOr("VISION_LOCK", visionLockFile)
	raw, err := os.ReadFile(lock)
	if err != nil {
		return fmt.Errorf("vision lockfile: %w", err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(raw))
	device := strings.ToLower(envOr("VISION_DEVICE", "cpu"))
	wheel := onnxruntimeCPU
	if device == "cuda" {
		wheel = onnxruntimeGPU
	}
	stamp := "vision=" + sum + " " + wheel
	basePython, _ := exec.LookPath("python3")
	if basePython == "" {
		basePython, _ = exec.LookPath("python")
	}
	return ensureVisionWith(ctx, dir, lock, stamp, wheel, basePython, runCmd)
}

func ensureVisionWith(ctx context.Context, dir, lock, stamp, wheel, basePython string, run func(context.Context, string, ...string) error) error {
	venv := filepath.Join(dir, "vision")
	venvPython := filepath.Join(venv, "bin", "python")
	if _, err := os.Stat(venvPython); err == nil {
		if run(ctx, venvPython, "-c", visionImportCheck) == nil && stampOK(dir, "vision", stamp) {
			return nil
		}
	}
	if basePython == "" {
		return fmt.Errorf("python3 not on PATH")
	}
	slog.Info("installing vision python runtime", "venv", venv, "wheel", wheel)
	ctx, cancel := context.WithTimeout(ctx, visionDownloadTimeout)
	defer cancel()
	_ = os.RemoveAll(venv)
	if err := run(ctx, basePython, "-m", "venv", venv); err != nil {
		return err
	}
	pip := filepath.Join(venv, "bin", "pip")
	if err := run(ctx, pip, "install", "--no-cache-dir", "-r", lock, wheel); err != nil {
		return err
	}
	if err := run(ctx, venvPython, "-c", visionImportCheck); err != nil {
		return fmt.Errorf("vision runtime import check: %w", err)
	}
	return writeStamp(dir, "vision", stamp)
}

const visionImportCheck = "import fastapi, uvicorn, numpy, onnx, onnxruntime, insightface; from insightface.model_zoo.scrfd import SCRFD; from insightface.model_zoo.arcface_onnx import ArcFaceONNX; from insightface.app.common import Face"

const textclsImportCheck = "import fastapi, uvicorn, numpy, tokenizers, onnx, onnxruntime, httpx"

func ensureTextcls(ctx context.Context, dir string) error {
	lock := envOr("TEXTCLS_LOCK", textclsLockFile)
	raw, err := os.ReadFile(lock)
	if err != nil {
		return fmt.Errorf("textcls lockfile: %w", err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(raw))
	device := strings.ToLower(envOr("TEXTCLS_DEVICE", envOr("VISION_DEVICE", "cpu")))
	wheel := onnxruntimeCPU
	if device == "cuda" {
		wheel = onnxruntimeGPU
	}
	stamp := "textcls=" + sum + " " + wheel
	basePython, _ := exec.LookPath("python3")
	if basePython == "" {
		basePython, _ = exec.LookPath("python")
	}
	return ensureTextclsWith(ctx, dir, lock, stamp, wheel, basePython, runCmd)
}

func ensureTextclsWith(ctx context.Context, dir, lock, stamp, wheel, basePython string, run func(context.Context, string, ...string) error) error {
	venv := filepath.Join(dir, "textcls")
	venvPython := filepath.Join(venv, "bin", "python")
	pythonExists := false
	if _, err := os.Stat(venvPython); err == nil {
		pythonExists = true
		if run(ctx, venvPython, "-c", textclsImportCheck) == nil && stampOK(dir, "textcls", stamp) {
			return nil
		}
	}
	if basePython == "" && !pythonExists {
		return fmt.Errorf("python3 not on PATH")
	}
	slog.Info("installing textcls python runtime", "venv", venv, "wheel", wheel)
	ctx, cancel := context.WithTimeout(ctx, visionDownloadTimeout)
	defer cancel()
	if !pythonExists {
		if err := run(ctx, basePython, "-m", "venv", venv); err != nil {
			return fmt.Errorf("create textcls venv: %w", err)
		}
	}
	pip := filepath.Join(venv, "bin", "pip")
	if err := installTextclsPackages(ctx, pip, lock, wheel, false, run); err != nil {
		return err
	}
	if err := run(ctx, venvPython, "-c", textclsImportCheck); err != nil {
		if repairErr := installTextclsPackages(ctx, pip, lock, wheel, true, run); repairErr != nil {
			return fmt.Errorf("repair textcls runtime: %w", repairErr)
		}
		if err := run(ctx, venvPython, "-c", textclsImportCheck); err != nil {
			return fmt.Errorf("validate textcls imports after repair: %w", err)
		}
	}
	return writeStamp(dir, "textcls", stamp)
}

func installTextclsPackages(ctx context.Context, pip, lock, wheel string, force bool, run func(context.Context, string, ...string) error) error {
	args := []string{"install", "--no-cache-dir"}
	if force {
		args = append(args, "--force-reinstall")
	}
	args = append(args, "-r", lock, wheel)
	if err := run(ctx, pip, args...); err != nil {
		return fmt.Errorf("install textcls requirements: %w", err)
	}
	return nil
}

func ensureDiarize(ctx context.Context, dir, device string) error {
	diarizeInstallMu.Lock()
	defer diarizeInstallMu.Unlock()
	lock := envOr("DIARIZE_LOCK", diarizeLockFile)
	raw, err := os.ReadFile(lock)
	if err != nil {
		return fmt.Errorf("diarize lockfile: %w", err)
	}
	device = strings.ToLower(strings.TrimSpace(device))
	if device != "cuda" {
		device = "cpu"
	}
	stamp := fmt.Sprintf("diarize=%x device=%s transformers=%s", sha256.Sum256(raw), device, diarizeTransformers)
	basePython, _ := exec.LookPath("python3")
	if basePython == "" {
		basePython, _ = exec.LookPath("python")
	}
	return ensureDiarizeWith(ctx, dir, lock, stamp, device, basePython, runCmd)
}

const diarizeImportCheck = "import torch, fastapi, uvicorn, transformers, librosa, resemblyzer, soundfile"

func ensureDiarizeWith(ctx context.Context, dir, lock, stamp, device, basePython string, run func(context.Context, string, ...string) error) error {
	venv := filepath.Join(dir, "diarize")
	venvPython := filepath.Join(venv, "bin", "python")
	pythonExists := false
	importsValid := false
	if _, err := os.Stat(venvPython); err == nil {
		pythonExists = true
		importsValid = run(ctx, venvPython, "-c", diarizeImportCheck) == nil
		if importsValid && stampOK(dir, "diarize", stamp) {
			return nil
		}
	}
	if basePython == "" && !pythonExists {
		return fmt.Errorf("python3 not on PATH")
	}
	slog.Info("installing diarize python runtime", "venv", venv, "device", device)
	ctx, cancel := context.WithTimeout(ctx, diarizeInstallTimeout)
	defer cancel()
	if !pythonExists {
		if err := run(ctx, basePython, "-m", "venv", venv); err != nil {
			return fmt.Errorf("create diarize venv: %w", err)
		}
	}
	pip := filepath.Join(venv, "bin", "pip")
	if err := installDiarizePackages(ctx, pip, lock, device, false, run); err != nil {
		return err
	}
	if err := run(ctx, venvPython, "-c", diarizeImportCheck); err != nil {
		// Recover once from interrupted installs that left stale package metadata.
		if repairErr := installDiarizePackages(ctx, pip, lock, device, true, run); repairErr != nil {
			return fmt.Errorf("repair diarize runtime: %w", repairErr)
		}
		if err := run(ctx, venvPython, "-c", diarizeImportCheck); err != nil {
			return fmt.Errorf("validate diarize imports after repair: %w", err)
		}
	}
	return writeStamp(dir, "diarize", stamp)
}

func installDiarizePackages(ctx context.Context, pip, lock, device string, force bool, run func(context.Context, string, ...string) error) error {
	args := []string{"install", "--no-cache-dir"}
	if force {
		args = append(args, "--force-reinstall")
	}
	if err := run(ctx, pip, append(append([]string(nil), args...), "-r", lock)...); err != nil {
		return fmt.Errorf("install diarize requirements: %w", err)
	}
	torchArgs := append(append([]string(nil), args...), "torch")
	if device == "cpu" {
		torchArgs = append(torchArgs, "--index-url", "https://download.pytorch.org/whl/cpu")
	}
	if err := run(ctx, pip, torchArgs...); err != nil {
		return fmt.Errorf("install diarize torch: %w", err)
	}
	transformersArgs := append(append([]string(nil), args...), diarizeTransformers)
	if err := run(ctx, pip, transformersArgs...); err != nil {
		return fmt.Errorf("install diarize transformers: %w", err)
	}
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func nextRestartDelay(current time.Duration) time.Duration {
	if current < 5*time.Second {
		return 5 * time.Second
	}
	next := current * 2
	if next > time.Minute {
		return time.Minute
	}
	return next
}

func stampOK(dir, name, want string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, name+".stamp"))
	return err == nil && strings.TrimSpace(string(raw)) == want
}

func writeStamp(dir, name, token string) error {
	return os.WriteFile(filepath.Join(dir, name+".stamp"), []byte(token+"\n"), 0o644)
}

func downloadExtractZst(ctx context.Context, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "rewind-ml")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %s", url, resp.Status)
	}
	body := io.Reader(resp.Body)
	if resp.ContentLength > 0 {
		slog.Info("ollama download", "bytes", resp.ContentLength)
		body = &progressReader{r: resp.Body, total: resp.ContentLength}
	}
	zr, err := zstd.NewReader(body)
	if err != nil {
		return err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if skipOllamaExtract(hdr.Name) {
			if hdr.Typeflag == tar.TypeReg {
				if _, err := io.Copy(io.Discard, tr); err != nil {
					return err
				}
			}
			continue
		}
		if err := writeTarFile(dest, hdr, tr); err != nil {
			return err
		}
	}
}

func writeTarFile(dest string, hdr *tar.Header, r io.Reader) error {
	name := filepath.Clean(hdr.Name)
	if name == "." || strings.HasPrefix(name, "..") {
		if hdr.Typeflag == tar.TypeReg {
			_, err := io.Copy(io.Discard, r)
			return err
		}
		return nil
	}
	target := filepath.Join(dest, name)
	if !strings.HasPrefix(target, filepath.Clean(dest)+string(os.PathSeparator)) && target != filepath.Clean(dest) {
		return fmt.Errorf("refusing path %s", hdr.Name)
	}
	switch hdr.Typeflag {
	case tar.TypeDir:
		return os.MkdirAll(target, 0o755)
	case tar.TypeSymlink:
		_ = os.Remove(target)
		return os.Symlink(hdr.Linkname, target)
	case tar.TypeReg:
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(hdr.Mode)|0o644)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, r)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		return closeErr
	default:
		return nil
	}
}

func runCmd(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

type progressReader struct {
	r     io.Reader
	n     int64
	last  int64
	total int64
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	if p.n-p.last >= 100<<20 {
		attrs := []any{"mb", p.n >> 20}
		if p.total > 0 {
			attrs = append(attrs, "of_mb", p.total>>20)
		}
		slog.Info("ollama download", attrs...)
		p.last = p.n
	}
	return n, err
}
