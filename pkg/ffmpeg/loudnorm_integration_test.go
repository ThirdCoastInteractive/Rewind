package ffmpeg

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestExportAudioMeasuresNearMinus14LUFS(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dir := t.TempDir()
	source := filepath.Join(dir, "source.wav")
	output := filepath.Join(dir, "normalized.wav")
	runFFmpegTest(t, ctx, ffmpegPath, "-hide_banner", "-y", "-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1", "-f", "lavfi", "-i", "sine=frequency=440:duration=4", "-af", "volume=0.02", "-c:a", "pcm_s16le", source)
	runFFmpegTest(t, ctx, ffmpegPath, "-hide_banner", "-y", "-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1", "-i", source, "-af", ExportLoudnormFilter, "-c:a", "pcm_s16le", output)

	measured, err := MeasureIntegratedLoudness(ctx, output)
	if err != nil {
		t.Fatal(err)
	}
	if measured < -15 || measured > -13 {
		t.Fatalf("normalized output measured %.2f LUFS, want near -14", measured)
	}
}

func runFFmpegTest(t *testing.T, ctx context.Context, binary string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(ctx, binary, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg %v: %v\n%s", args, err, out)
	}
	return string(out)
}
