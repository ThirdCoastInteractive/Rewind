package encode

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// runFFmpegOutput executes ffmpeg with bounded stdout capture and optional
// inherited anonymous assets. It never creates an output file.
func runFFmpegOutput(ctx context.Context, args []string, stdin io.Reader, extraFiles []*os.File, limit int64) ([]byte, error) {
	return runFFmpegOutputEnv(ctx, args, stdin, extraFiles, limit, nil)
}

func runFFmpegOutputEnv(ctx context.Context, args []string, stdin io.Reader, extraFiles []*os.File, limit int64, env []string) ([]byte, error) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg executable unavailable: %w", err)
	}
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	cmd.Stdin = stdin
	if runtime.GOOS == "linux" {
		cmd.ExtraFiles = extraFiles
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stdout boundedBuffer
	stdout.limit = limit
	var stderr boundedBuffer
	stderr.limit = 128 << 10
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if stdout.overflow {
			return nil, fmt.Errorf("ffmpeg output exceeds %d-byte limit", limit)
		}
		return nil, fmt.Errorf("%w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	if stdout.overflow {
		return nil, fmt.Errorf("ffmpeg output exceeds %d-byte limit", limit)
	}
	return stdout.Bytes(), nil
}

type boundedBuffer struct {
	bytes.Buffer
	limit    int64
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.limit > 0 && int64(b.Len()+len(p)) > b.limit {
		b.overflow = true
		return len(p), nil
	}
	return b.Buffer.Write(p)
}
