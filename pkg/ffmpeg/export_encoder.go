package ffmpeg

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"
)

var nvencProbe struct {
	sync.Mutex
	available bool
	checked   time.Time
}

// ExportVideoOptions selects the configured H.264 export encoder. CPU remains
// the default; auto and nvenc use NVENC only after a cached real-device smoke test.
func ExportVideoOptions(format, mode, quality string) []Option {
	format = strings.ToLower(strings.TrimSpace(format))
	if !exportFormatSupportsNVENC(format) {
		return nil
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "auto" && mode != "nvenc" {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(quality), "max") {
		slog.Info("using libx264 for maximum-quality export until NVENC is calibrated")
		return nil
	}
	if !NVENCAvailable() {
		slog.Warn("NVENC requested but unavailable; using libx264", "mode", mode)
		return nil
	}
	if PreviewQuality(quality) {
		slog.Info("using NVENC for preview export")
		return previewNVENCOptions()
	}
	slog.Info("using NVENC for H.264 export", "quality", quality)
	return []Option{
		VideoCodec("h264_nvenc"),
		OptionFunc(func(cmd *Command) {
			cmd.postInput = append(cmd.postInput, nvencHighCodecArgs()...)
		}),
		PixelFormat("yuv420p"),
	}
}

// nvencHighCodecArgs is the GPU counterpart of x264 CRF 21 / medium.
// p7 with a 32-frame lookahead and CQ 16 is slower than that tier and was
// ignoring the CRF the export controls show.
func nvencHighCodecArgs() []string {
	return []string{"-preset", "p4", "-tune", "hq", "-rc", "vbr", "-cq", "21", "-b:v", "0", "-spatial-aq", "1", "-temporal-aq", "1", "-rc-lookahead", "8", "-profile:v", "high"}
}

func previewNVENCOptions() []Option {
	return []Option{
		VideoCodec("h264_nvenc"),
		OptionFunc(func(cmd *Command) {
			cmd.postInput = append(cmd.postInput, "-preset", "p1", "-rc", "vbr", "-cq", "32", "-b:v", "0")
		}),
		PixelFormat("yuv420p"),
	}
}

func exportFormatSupportsNVENC(format string) bool {
	format = strings.ToLower(strings.TrimSpace(format))
	return format == "" || format == "mp4"
}

// NVENCAvailable checks that FFmpeg can initialize a real NVENC session.
// Successful probes are cached. Failed probes expire so temporary device
// pressure at startup cannot disable GPU encoding for the process lifetime.
func NVENCAvailable() bool {
	nvencProbe.Lock()
	defer nvencProbe.Unlock()
	if nvencProbe.available || (!nvencProbe.checked.IsZero() && time.Since(nvencProbe.checked) < 10*time.Second) {
		return nvencProbe.available
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=black:s=640x360:d=0.1", "-frames:v", "3", "-c:v", "h264_nvenc"}
	args = append(args, nvencHighCodecArgs()...)
	args = append(args, "-f", "null", "-")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput()
	nvencProbe.available = err == nil || isNVENCResourcePressure(&Error{Stderr: string(output)})
	nvencProbe.checked = time.Now()
	return nvencProbe.available
}

func nvencPresetName(value string) bool {
	switch value {
	case "p1", "p2", "p3", "p4", "p5", "p6", "p7":
		return true
	default:
		return false
	}
}

func isNVENCResourcePressure(err error) bool {
	var fferr *Error
	if !errors.As(err, &fferr) {
		return false
	}
	s := strings.ToLower(fferr.Stderr)
	return strings.Contains(s, "cuda_error_out_of_memory") || strings.Contains(s, "out of memory while creating encoder") || strings.Contains(s, "too many concurrent sessions") || (strings.Contains(s, "openencodesessionex") && strings.Contains(s, "out of memory"))
}

// ResolveEncoderArgs splits a stacked libx264+NVENC command into the argv
// ffmpeg should run and the libx264 argv used only if NVENC fails to
// initialize. The running command has one video codec, one pixel format,
// and no libx264 -crf.
func ResolveEncoderArgs(args []string) (run, cpu []string) {
	cpu = CPURetryArgs(args)
	if len(cpu) == 0 {
		return args, nil
	}
	return withoutSupersededX264Args(args), cpu
}

// withoutSupersededX264Args removes the libx264 codec, its CRF, and its
// preset when h264_nvenc is also present. Those options stay available
// through CPURetryArgs. FFmpeg otherwise warns, ignores -crf, and keeps
// whichever -c:v and -pix_fmt came last.
func withoutSupersededX264Args(args []string) []string {
	if !hasVideoCodec(args, "h264_nvenc") {
		return args
	}
	lastPix := -1
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-pix_fmt" {
			lastPix = i
		}
	}
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "-c:v" && i+1 < len(args) && args[i+1] == "libx264" {
			i++
			continue
		}
		if args[i] == "-crf" && i+1 < len(args) {
			i++
			continue
		}
		if args[i] == "-preset" && i+1 < len(args) && !nvencPresetName(args[i+1]) {
			i++
			continue
		}
		if args[i] == "-pix_fmt" && i != lastPix && i+1 < len(args) {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

func hasVideoCodec(args []string, codec string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-c:v" && args[i+1] == codec {
			return true
		}
	}
	return false
}

// CPURetryArgs changes an NVENC command back to the existing libx264
// quality settings while removing NVENC-only options.
func CPURetryArgs(args []string) []string {
	hasNVENC := false
	out := make([]string, 0, len(args))
	hasX264 := false
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-c:v" && args[i+1] == "libx264" {
			hasX264 = true
		}
		if args[i] == "-c:v" && args[i+1] == "h264_nvenc" {
			hasNVENC = true
		}
	}
	if !hasNVENC {
		return nil
	}
	seenPix := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-pix_fmt" && i+1 < len(args) {
			if seenPix {
				i++
				continue
			}
			seenPix = true
		}
		if a == "-c:v" && i+1 < len(args) && args[i+1] == "h264_nvenc" {
			if !hasX264 {
				out = append(out, "-c:v", "libx264")
			}
			i++
			continue
		}
		switch a {
		case "-preset":
			if i+1 < len(args) && nvencPresetName(args[i+1]) {
				i++
				continue
			}
		case "-tune", "-rc", "-cq", "-b:v", "-spatial-aq", "-temporal-aq", "-rc-lookahead", "-profile:v":
			i++ // discard the value paired with this NVENC option
			continue
		}
		out = append(out, a)
	}
	return out
}

// IsNVENCInitializationError identifies device/session setup failures eligible
// for a CPU retry. It deliberately excludes arbitrary encode, filter, and I/O errors.
func IsNVENCInitializationError(err error) bool {
	if isNVENCResourcePressure(err) {
		return true
	}
	var fferr *Error
	if !errors.As(err, &fferr) {
		return false
	}
	s := strings.ToLower(fferr.Stderr)
	for _, marker := range []string{
		"cannot load libcuda", "cannot load libnvidia-encode", "no capable devices found",
		"no nvenc capable devices found", "openencodesessionex failed", "failed to open nvenc",
		"cannot init cuda", "failed to initialise nvenc", "failed to initialize nvenc",
		"too many concurrent sessions", "out of memory while creating encoder",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// RunWithEncoderRetry retries an NVENC initialization failure with the
// supplied CPU args. Progress and process-start callbacks apply to each attempt.
func RunWithEncoderRetry(ctx context.Context, args, cpuArgs []string, onStart func(*Process) error, onProgress func(Progress)) error {
	return RunWithEncoderRetryPath(ctx, "ffmpeg", args, cpuArgs, onStart, onProgress)
}

// RunWithEncoderRetryPath is RunWithEncoderRetry using an explicit
// executable path for both the hardware attempt and its CPU fallback.
func RunWithEncoderRetryPath(ctx context.Context, executable string, args, cpuArgs []string, onStart func(*Process) error, onProgress func(Progress)) error {
	args = withProgressArgs(withoutSupersededX264Args(args))
	if len(cpuArgs) > 0 {
		cpuArgs = withProgressArgs(cpuArgs)
	}
	start := func(ctx context.Context, args []string, progress chan<- Progress) (*Process, error) {
		return StartWithPath(ctx, executable, args, progress)
	}
	return runWithEncoderRetry(ctx, args, cpuArgs, start, onStart, onProgress)
}

func runWithEncoderRetry(ctx context.Context, args, cpuArgs []string, start func(context.Context, []string, chan<- Progress) (*Process, error), onStart func(*Process) error, onProgress func(Progress)) error {
	return runWithEncoderRetryWait(ctx, args, cpuArgs, start, onStart, onProgress, func(ctx context.Context) error {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	})
}

func runWithEncoderRetryWait(ctx context.Context, args, cpuArgs []string, start func(context.Context, []string, chan<- Progress) (*Process, error), onStart func(*Process) error, onProgress func(Progress), wait func(context.Context) error) error {
	attempts := [][]string{args}
	if len(cpuArgs) > 0 {
		attempts = append(attempts, cpuArgs)
	}
	resourceRetries := 0
	for index := 0; index < len(attempts); {
		attempt := attempts[index]
		if err := ctx.Err(); err != nil {
			return err
		}
		progress := make(chan Progress, 100)
		proc, err := start(ctx, attempt, progress)
		if err != nil {
			return err
		}
		if onStart != nil {
			if err := onStart(proc); err != nil {
				_ = proc.Kill()
				for range progress {
				}
				_ = proc.Wait()
				return err
			}
		}
		frames := int64(0)
		for p := range progress {
			if p.Frame > frames {
				frames = p.Frame
			}
			if onProgress != nil {
				onProgress(p)
			}
		}
		err = proc.Wait()
		if err == nil {
			return nil
		}
		if index == 0 && frames == 0 && isNVENCResourcePressure(err) && resourceRetries < 15 {
			resourceRetries++
			slog.Warn("GPU busy; waiting before retrying unchanged NVENC export", "retry", resourceRetries)
			if err := wait(ctx); err != nil {
				return err
			}
			continue
		}
		if frames > 0 || !shouldRetryCPU(ctx, err, index+1 < len(attempts)) {
			return err
		}
		slog.Warn("NVENC initialization failed; retrying export with libx264", "error", err)
		index++
	}
	return nil
}

func shouldRetryCPU(ctx context.Context, err error, hasRetry bool) bool {
	return ctx.Err() == nil && hasRetry && IsNVENCInitializationError(err)
}
