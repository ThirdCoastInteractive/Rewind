package ffmpeg

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestExportDecoderThreadCapPreservesDecodedFrames(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	source := filepath.Join(t.TempDir(), "source.mkv")
	runFFmpegTest(t, ctx, ffmpegPath,
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=128x72:rate=24:duration=2",
		"-c:v", "ffv1", source)

	decode := func(threads string) []byte {
		t.Helper()
		args := []string{"-hide_banner", "-loglevel", "error", "-threads", threads, "-i", source,
			"-map", "0:v:0", "-f", "framemd5", "pipe:1"}
		out, err := exec.CommandContext(ctx, ffmpegPath, args...).Output()
		if err != nil {
			t.Fatalf("decode with %s decoder threads: %v", threads, err)
		}
		return out
	}
	if one, four := decode("1"), decode("4"); !bytes.Equal(one, four) {
		t.Fatal("decoder thread cap changed the decoded frame checksums")
	}
}
