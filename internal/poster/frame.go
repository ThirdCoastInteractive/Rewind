package poster

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"strconv"
	"time"
)

// ExtractFrame returns the real frame at t seconds. It does not synthesize
// a picture. A missing file is ErrNotFound.
func ExtractFrame(ctx context.Context, file string, t float64) (image.Image, error) {
	if file == "" {
		return nil, ErrNotFound
	}
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() {
		return nil, ErrNotFound
	}
	if t < 0 {
		t = 0
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-ss", strconv.FormatFloat(t, 'f', 3, 64),
		"-i", file,
		"-frames:v", "1",
		"-f", "image2pipe", "-vcodec", "png", "pipe:1",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.String()
		if len(msg) > 400 {
			msg = msg[:400]
		}
		return nil, fmt.Errorf("ffmpeg frame: %w: %s", err, msg)
	}
	img, err := png.Decode(&stdout)
	if err != nil {
		return nil, fmt.Errorf("ffmpeg frame: %w", err)
	}
	return img, nil
}
