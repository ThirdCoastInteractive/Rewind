package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/captions"
)

const (
	defaultWhisperModelDir = "/models/whisper"
	defaultWhisperCmd      = "whisper-cli"
)

var modelNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// errNoAudio is a terminal skip for mute / video-only files (no audio stream).
var errNoAudio = errors.New("no audio stream")

// errAudioEnded means a requested window decoded no samples. The container
// duration can still extend past the last byte of a truncated file.
var errAudioEnded = errors.New("audio ends before this slice")

// emptyWavBytes is shorter than 50 ms of 16 kHz mono s16. ffmpeg still exits 0
// when a seek lands past the last sample and the wav is only a header.
const emptyWavBytes = 44 + 1600

type whisperConfig struct {
	Cmd              string
	Model            string
	ModelDir         string
	Language         string
	Task             string
	Translate        bool
	Device           string
	Threads          int
	ThreadsSupported bool
	JSONOutput       bool
	DTWModel         string
	FlashAttention   bool
	ServerArgs       string
	Extra            []string
	Timeout          time.Duration
	Prompt           string
	ResetTextContext bool // A range repair decodes its own source audio in isolation.
	// Stats receives the device and real-time factor when non-nil.
	Stats *whisperRunStats
}

func loadWhisperConfig(contexts ...context.Context) whisperConfig {
	var ctx context.Context
	if len(contexts) > 0 {
		ctx = contexts[0]
	}
	cfg := whisperConfig{
		Cmd:        envOr("WHISPER_CMD", defaultWhisperCmd),
		Model:      runtimecfg.Env(ctx, "WHISPER_MODEL"),
		ModelDir:   envOr("WHISPER_MODEL_DIR", defaultWhisperModelDir),
		Language:   strings.TrimSpace(runtimecfg.Env(ctx, "WHISPER_LANGUAGE")),
		Task:       runtimecfg.Env(ctx, "WHISPER_TASK"),
		Device:     runtimecfg.Env(ctx, "WHISPER_DEVICE"),
		Threads:    whisperThreads(ctx),
		ServerArgs: runtimecfg.Env(ctx, "WHISPER_SERVER_ARGS"),
	}
	cfg.DTWModel = whisperDTWPreset(cfg.Model)
	cfg.Translate = strings.EqualFold(cfg.Task, "translate")
	if extra := strings.TrimSpace(os.Getenv("WHISPER_ARGS")); extra != "" {
		cfg.Extra = strings.Fields(extra)
	}
	if n, err := strconv.Atoi(strings.TrimSpace(runtimecfg.Env(ctx, "WHISPER_TIMEOUT_SECONDS"))); err == nil && n > 0 {
		cfg.Timeout = time.Duration(n) * time.Second
	}
	return cfg
}

func ggmlBinName(model string) (string, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		model = runtimecfg.DefaultWhisperModel
	}
	if strings.Contains(model, "..") || strings.ContainsAny(model, `/\`) {
		return "", fmt.Errorf("whisper: invalid model name")
	}
	base := filepath.Base(model)
	if strings.HasPrefix(base, "ggml-") && strings.HasSuffix(base, ".bin") {
		stem := strings.TrimSuffix(strings.TrimPrefix(base, "ggml-"), ".bin")
		if !modelNameRe.MatchString(stem) {
			return "", fmt.Errorf("whisper: invalid model name %q", model)
		}
		return base, nil
	}
	if !modelNameRe.MatchString(base) {
		return "", fmt.Errorf("whisper: invalid model name %q", model)
	}
	return "ggml-" + base + ".bin", nil
}

// whisperDTWPreset returns the alignment-head preset supported by whisper.cpp.
// Unknown model aliases omit DTW instead of passing an invalid preset.
func whisperDTWPreset(model string) string {
	model = strings.TrimSpace(strings.ToLower(model))
	if model == "" {
		model = runtimecfg.DefaultWhisperModel
	}
	model = strings.TrimSuffix(strings.TrimPrefix(model, "ggml-"), ".bin")
	model = strings.ReplaceAll(model, "-", ".")
	switch model {
	case "tiny", "tiny.en", "base", "base.en", "small", "small.en", "medium", "medium.en",
		"large.v1", "large.v2", "large.v3", "large.v3.turbo":
		return model
	default:
		return ""
	}
}

func requireWhisperFullJSON(help, videoID string) error {
	if !whisperHelpHasFlag(help, "-ojf") {
		return fmt.Errorf("whisper: video %s requires whisper.cpp full JSON output (-ojf) for word timings", videoID)
	}
	return nil
}

func validateWhisperDTWFlags(cfg whisperConfig) error {
	if cfg.DTWModel == "" {
		return nil
	}
	for _, arg := range append(append([]string(nil), cfg.Extra...), strings.Fields(cfg.ServerArgs)...) {
		if arg == "-fa" || arg == "--flash-attn" {
			return fmt.Errorf("whisper: flash attention conflicts with DTW word timestamps; remove %s from extra arguments", arg)
		}
	}
	return nil
}

func whisperModelPath(cfg whisperConfig) (string, error) {
	name, err := ggmlBinName(cfg.Model)
	if err != nil {
		return "", err
	}
	return filepath.Join(cfg.ModelDir, name), nil
}

// requireWhisperModel stats the GGML file. Missing → waiting_model. Never downloads.
func requireWhisperModel(cfg whisperConfig) (string, error) {
	path, err := whisperModelPath(cfg)
	if err != nil {
		return "", fmt.Errorf("%w: %v", mlcore.ErrWaitingModel, err)
	}
	if mlcore.ModelCheck(path) == mlcore.StatusWaitingModel {
		return "", fmt.Errorf("%w: whisper model not found at %s (install explicitly; worker will not download)", mlcore.ErrWaitingModel, path)
	}
	return path, nil
}

func whisperCLIArgs(modelPath, wavPath, outPrefix string, cfg whisperConfig) []string {
	format := "-ovtt"
	if cfg.JSONOutput {
		format = "-ojf"
	}
	args := []string{
		"-m", modelPath,
		"-f", wavPath,
		format,
		"-of", outPrefix,
		"-np",
	}
	if cfg.ThreadsSupported {
		threads := cfg.Threads
		if threads <= 0 {
			threads = runtime.NumCPU() - 2
			if threads < 1 {
				threads = 1
			}
		}
		args = append(args, "-t", strconv.Itoa(threads))
	}
	if cfg.FlashAttention && cfg.DTWModel == "" {
		args = append(args, "-fa")
	}
	if cfg.DTWModel != "" {
		args = append(args, "-dtw", cfg.DTWModel)
	}
	if cfg.Language != "" && !strings.EqualFold(cfg.Language, "auto") {
		args = append(args, "-l", cfg.Language)
	}
	if cfg.Translate {
		args = append(args, "-tr")
	}
	if strings.EqualFold(cfg.Device, "cpu") {
		args = append(args, "-ng")
	}
	if cfg.Prompt != "" {
		args = append(args, "--prompt", cfg.Prompt)
	}
	args = append(args, cfg.Extra...)
	if cfg.ResetTextContext {
		args = append(args, "-mc", "0")
	}
	return args
}

func extractWav16kArgs(videoPath, wavPath string, bounds ...float64) []string {
	args := []string{"-hide_banner", "-y", "-hwaccel", "none", "-threads", "4"}
	if len(bounds) == 2 {
		args = append(args, "-ss", strconv.FormatFloat(bounds[0], 'f', 3, 64))
	}
	args = append(args, "-i", videoPath)
	if len(bounds) == 2 {
		args = append(args, "-t", strconv.FormatFloat(bounds[1]-bounds[0], 'f', 3, 64))
	}
	args = append(args, "-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", wavPath)
	return args
}

func extractWav16k(ctx context.Context, videoPath, wavPath string, bounds ...float64) (err error) {
	ctx, end := observability.Start(ctx, "ffmpeg", attribute.String("ffmpeg.op", "wav"))
	defer func() { end(err) }()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return fmt.Errorf("whisper: ffmpeg not found: %w", err)
	}
	args := extractWav16kArgs(videoPath, wavPath, bounds...)
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if ffmpegNoAudioOutput(msg) {
			return fmt.Errorf("%w: %s", errNoAudio, msg)
		}
		return fmt.Errorf("whisper: extract wav: %w (%s)", err, msg)
	}
	if len(bounds) == 2 && bounds[1] > bounds[0]+1 && !wavHasSamples(wavPath) {
		return fmt.Errorf("%w at %.3fs", errAudioEnded, bounds[0])
	}
	return nil
}

// wavHasSamples reports whether path holds enough PCM to be a real window.
// A header-only wav is what ffmpeg writes when the seek is past the media.
func wavHasSamples(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return info.Size() >= emptyWavBytes
}

// audioIndexedAt reports whether an audio packet is indexed in [start, end).
// A truncated file has no packet there even when the container duration is longer.
func audioIndexedAt(ctx context.Context, path string, start, end float64) (bool, error) {
	return streamIndexedAt(ctx, path, "a:0", start, end)
}

func streamIndexedAt(ctx context.Context, path, stream string, start, end float64) (bool, error) {
	if end <= start {
		return false, nil
	}
	if end-start > 30 {
		end = start + 30
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return false, fmt.Errorf("ffprobe not found: %w", err)
	}
	interval := strconv.FormatFloat(start, 'f', 3, 64) + "%" + strconv.FormatFloat(end, 'f', 3, 64)
	cmd := exec.CommandContext(ctx, ffprobe, "-hide_banner", "-v", "error",
		"-select_streams", stream,
		"-show_entries", "packet=pts_time",
		"-read_intervals", interval,
		"-of", "csv=p=0",
		path)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err = cmd.Run(); err != nil {
		return false, fmt.Errorf("ffprobe %s packets: %w: %s", stream, err, strings.TrimSpace(stderr.String()))
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		pts, err := strconv.ParseFloat(strings.TrimSpace(line), 64)
		if err == nil && pts >= start && pts < end {
			return true, nil
		}
	}
	return false, nil
}

func ffmpegNoAudioOutput(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "does not contain any stream") ||
		strings.Contains(low, "output file #0 does not contain any stream") ||
		strings.Contains(low, "stream map '0:a") ||
		strings.Contains(low, "matches no streams")
}

func generateCaptionsWithWhisperConfig(ctx context.Context, videoPath, videoID, outputDir string, cfg whisperConfig, bounds ...float64) (captionPath, lang string, err error) {
	ctx, end := observability.Start(ctx, "whisper", attribute.String("whisper.device", strings.TrimSpace(cfg.Device)))
	defer func() { end(err) }()
	videoPath = strings.TrimSpace(videoPath)
	videoID = strings.TrimSpace(videoID)
	outputDir = strings.TrimSpace(outputDir)
	if videoPath == "" || videoID == "" || outputDir == "" {
		return "", "", fmt.Errorf("whisper: missing inputs")
	}
	if cfg.DTWModel == "" {
		cfg.DTWModel = whisperDTWPreset(cfg.Model)
		if cfg.DTWModel == "" {
			return "", "", fmt.Errorf("whisper: no DTW alignment preset for model %q", cfg.Model)
		}
	}
	if err := validateWhisperDTWFlags(cfg); err != nil {
		return "", "", err
	}
	// cuda slices go to the persistent server. cpu and auto use whisper-cli.
	// A CUDA request with no pool returns an error instead of a CPU transcript.
	cuda := whisperGPUDevice(cfg.Device)
	tryPool := cuda && whisperPool.available()
	if cuda && !tryPool {
		// Wait for a server. Counting this as a caption failure burns the cap
		// while the card is short of the reserve and the pool stays at zero.
		return "", "", fmt.Errorf("%w: whisper pool is down for %s", mlcore.ErrWaitingModel, videoID)
	}
	cliHelp := ""
	if !tryPool {
		if err := probeWhisperCLI(ctx, cfg); err != nil {
			return "", "", err
		}
		cliHelp = whisperCLIHelp(ctx, cfg.Cmd)
		if err := requireWhisperFullJSON(cliHelp, videoID); err != nil {
			return "", "", err
		}
	}
	if _, err := requireWhisperModel(cfg); err != nil {
		return "", "", err
	}

	langTag := "und"
	if cfg.Translate {
		langTag = "en"
	} else if cfg.Language != "" && !strings.EqualFold(cfg.Language, "auto") {
		langTag = cfg.Language
	}

	ctxToUse := ctx
	if cfg.Timeout > 0 {
		var cancel context.CancelFunc
		ctxToUse, cancel = context.WithTimeout(ctx, cfg.Timeout)
		defer cancel()
	}

	wavPath := filepath.Join(outputDir, videoID+".whisper.wav")
	defer os.Remove(wavPath)
	if !tryPool && !strings.EqualFold(cfg.Device, "cpu") {
		if err := admitModel(ctxToUse, "whisper"); err != nil {
			return "", "", err
		}
	}
	if err := extractWav16k(ctxToUse, videoPath, wavPath, bounds...); err != nil {
		return "", "", err
	}
	span := whisperSpanSeconds(wavPath, bounds)
	started := time.Now()
	dest := filepath.Join(outputDir, videoID+".captions."+langTag+".json")

	if tryPool {
		output, err := whisperPool.infer(ctxToUse, wavPath, cfg)
		if err != nil {
			return "", "", err
		}
		if err := os.WriteFile(dest, []byte(output), 0o644); err != nil {
			return "", "", fmt.Errorf("whisper write JSON: %w", err)
		}
		noteWhisperSlice(cfg, "cuda", span, started)
		return dest, langTag, nil
	}

	modelPath, err := requireWhisperModel(cfg)
	if err != nil {
		return "", "", err
	}
	outPrefix := filepath.Join(outputDir, videoID+".whisper")
	help := cliHelp
	cfg.JSONOutput = true
	if !whisperHelpHasFlag(help, "-dtw") {
		cfg.DTWModel = ""
	}
	cfg.FlashAttention = strings.Contains(help, "-fa")
	cfg.ThreadsSupported = strings.Contains(help, "-t")
	args := whisperCLIArgs(modelPath, wavPath, outPrefix, cfg)
	var buf bytes.Buffer
	cmd := exec.CommandContext(ctxToUse, cfg.Cmd, args...)
	cmd.Env = whisperLibraryEnv()
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		return "", "", classifyWhisperFailure(err, buf.String())
	}

	cand := outPrefix + ".json"
	if _, err := os.Stat(cand); err != nil {
		matches, _ := filepath.Glob(outPrefix + "*.json")
		if len(matches) == 0 {
			return "", "", fmt.Errorf("whisper.cpp output not found in %s", outputDir)
		}
		cand = matches[0]
	}

	resultPath := dest
	if filepath.Clean(cand) != filepath.Clean(resultPath) {
		if err := moveOrCopyFile(cand, resultPath); err != nil {
			return "", "", fmt.Errorf("whisper move: %w", err)
		}
	}
	raw, readErr := os.ReadFile(resultPath)
	if readErr != nil {
		return "", "", readErr
	}
	if _, parseErr := captions.ParseWhisperJSON(raw); parseErr != nil {
		return "", "", parseErr
	}
	noteWhisperSlice(cfg, whisperCLIDevice(cfg), span, started)
	return resultPath, langTag, nil
}

func whisperCLIDevice(cfg whisperConfig) string {
	if strings.EqualFold(strings.TrimSpace(cfg.Device), "cpu") {
		return "cpu"
	}
	return "cuda"
}

func whisperSpanSeconds(wavPath string, bounds []float64) float64 {
	if len(bounds) == 2 && bounds[1] > bounds[0] {
		return bounds[1] - bounds[0]
	}
	info, err := os.Stat(wavPath)
	if err != nil {
		return 0
	}
	n := info.Size() - 44
	if n <= 0 {
		return 0
	}
	return float64(n) / 32000
}

func noteWhisperSlice(cfg whisperConfig, device string, span float64, started time.Time) {
	elapsed := time.Since(started)
	rtf := 0.0
	if span > 0 && elapsed > 0 {
		rtf = math.Round((span/elapsed.Seconds())*1000) / 1000
	}
	slog.Info("whisper slice", "device", device, "rtf", rtf, "slice_seconds", span, "elapsed_seconds", elapsed.Seconds())
	if cfg.Stats != nil {
		cfg.Stats.Device = device
		cfg.Stats.RTF = rtf
	}
}

// whisperLibraryEnv keeps whisper.cpp on /usr/local/lib and out of Ollama's
// ggml, which aborts with GGML_ASSERT(device) when whisper-cli loads it.
func whisperLibraryEnv() []string {
	const whisperLib = "/usr/local/lib"
	env := os.Environ()
	out := make([]string, 0, len(env)+1)
	var rest []string
	for _, e := range env {
		if strings.HasPrefix(e, "LD_LIBRARY_PATH=") {
			for _, p := range strings.Split(strings.TrimPrefix(e, "LD_LIBRARY_PATH="), string(os.PathListSeparator)) {
				if p == "" || p == whisperLib || strings.Contains(filepath.ToSlash(p), "/lib/ollama") {
					continue
				}
				rest = append(rest, p)
			}
			continue
		}
		out = append(out, e)
	}
	ld := whisperLib
	if len(rest) > 0 {
		ld = whisperLib + string(os.PathListSeparator) + strings.Join(rest, string(os.PathListSeparator))
	}
	return append(out, "LD_LIBRARY_PATH="+ld)
}

func classifyWhisperFailure(err error, output string) error {
	if err == nil {
		return nil
	}
	msg := err.Error() + " " + output
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(msg, "libcuda.so") || strings.Contains(msg, "CUDA_ERROR"):
		return fmt.Errorf("%w: whisper.cpp needs a CUDA runtime (output=%s)", mlcore.ErrInfrastructure, strings.TrimSpace(output))
	case strings.Contains(low, "cannot open shared object file") ||
		strings.Contains(low, "error while loading shared libraries") ||
		strings.Contains(err.Error(), "exit status 127"):
		return fmt.Errorf("%w: whisper.cpp is not runnable (output=%s)", mlcore.ErrInfrastructure, strings.TrimSpace(output))
	default:
		return fmt.Errorf("whisper.cpp failed: %w (output=%s)", err, strings.TrimSpace(output))
	}
}

// probeWhisperCLI runs whisper-cli -h with a short timeout. Missing CUDA /
// broken dynamic linker fail here instead of after a minutes-long WAV extract.
func probeWhisperCLI(ctx context.Context, cfg whisperConfig) error {
	if _, err := exec.LookPath(cfg.Cmd); err != nil {
		return fmt.Errorf("%w: whisper-cli not found (%s)", mlcore.ErrWaitingModel, cfg.Cmd)
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, cfg.Cmd, "-h")
	cmd.Env = whisperLibraryEnv()
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	if err == nil {
		return nil
	}
	classified := classifyWhisperFailure(err, buf.String())
	if errors.Is(classified, mlcore.ErrInfrastructure) || errors.Is(classified, mlcore.ErrWaitingModel) {
		return classified
	}
	// Non-zero -h is still a runnable binary (usage/help).
	return nil
}

var whisperCLIHelpCache sync.Map

func whisperCLIHelp(ctx context.Context, bin string) string {
	if help, ok := whisperCLIHelpCache.Load(bin); ok {
		return help.(string)
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, path, "--help")
	cmd.Env = whisperLibraryEnv()
	out, runErr := cmd.CombinedOutput()
	help := string(out)
	if cctx.Err() == nil && runErr == nil && strings.TrimSpace(help) != "" {
		whisperCLIHelpCache.Store(bin, help)
	}
	return help
}

func logWhisperStartupInfo() {
	cfg := loadWhisperConfig()
	slog.Info("whisper.cpp config",
		"cmd", cfg.Cmd,
		"model", cfg.Model,
		"model_dir", cfg.ModelDir,
		"language", cfg.Language,
		"task", cfg.Task,
		"device", cfg.Device,
	)
	if err := probeWhisperCLI(context.Background(), cfg); err != nil {
		slog.Warn("whisper-cli not runnable; transcribe will not be claimed until cooldown expires", "cmd", cfg.Cmd, "error", err)
	}
	path, err := whisperModelPath(cfg)
	if err != nil {
		slog.Warn("whisper model path", "error", err)
		return
	}
	if mlcore.ModelCheck(path) == mlcore.StatusWaitingModel {
		slog.Warn("whisper model missing; transcribe jobs will sit in waiting_model (will not download)", "path", path)
		return
	}
	slog.Info("whisper model present", "path", path)
}

func moveOrCopyFile(srcPath, destPath string) error {
	if err := os.Rename(srcPath, destPath); err == nil {
		return nil
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(destPath)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(destPath)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(destPath)
		return closeErr
	}
	_ = os.Remove(srcPath)
	return nil
}
