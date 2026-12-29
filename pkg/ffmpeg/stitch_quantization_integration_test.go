package ffmpeg

import (
	"context"
	"encoding/binary"
	"math"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestStitchQuantizedCutsKeepDurationAndLocalCensorTiming(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mkv")
	fixture := exec.CommandContext(ctx, ffmpegPath,
		"-hide_banner", "-loglevel", "error", "-y",
		"-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1",
		"-f", "lavfi", "-i", "color=c=black:s=16x16:r=30:d=1",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=1",
		"-map", "0:v:0", "-map", "1:a:0", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "pcm_s16le", source)
	if out, err := fixture.CombinedOutput(); err != nil {
		t.Fatalf("generate source fixture: %v (%s)", err, out)
	}
	segments := make([]Segment, 30)
	for i := range segments {
		segments[i] = Segment{
			Type: SegmentClip, Input: source, Duration: 33333333 * time.Nanosecond, HasAudio: true,
			AudioFilters: []string{"volume=0:enable='between(t\\,0\\,0.016)'"},
		}
	}
	output := filepath.Join(dir, "stitched.mkv")
	cmd := StitchCommandFPSStrict(segments, nil, output, nil, nil, 16, 16, 30,
		VideoCodec("libx264"), Preset("ultrafast"), CRF(30), PixelFormat("yuv420p"), AudioCodec("pcm_s16le"))
	if err := cmd.Run(ctx); err != nil {
		t.Fatalf("render one-frame cuts: %v", err)
	}
	probe, err := Probe(ctx, output)
	if err != nil {
		t.Fatalf("probe stitched fixture: %v", err)
	}
	if math.Abs(probe.Duration-1) > 0.002 {
		t.Fatalf("stitched duration %.6fs, want 1s for 30 one-frame cuts", probe.Duration)
	}
	pcm, err := exec.CommandContext(ctx, ffmpegPath, "-hide_banner", "-loglevel", "error", "-i", output,
		"-map", "0:a:0", "-ac", "1", "-ar", "48000", "-f", "f32le", "pipe:1").Output()
	if err != nil {
		t.Fatalf("decode stitched audio: %v", err)
	}
	const samplesPerCut = 1600 // 48 kHz / 30 fps
	if got := len(pcm) / 4; got < 30*samplesPerCut-8 || got > 30*samplesPerCut+8 {
		t.Fatalf("stitched audio has %d samples, want about %d", got, 30*samplesPerCut)
	}
	for cut := 0; cut < 30; cut++ {
		base := cut * samplesPerCut
		silent, active := 0.0, 0.0
		for i := 0; i < 600; i++ {
			v := float64(math.Float32frombits(binary.LittleEndian.Uint32(pcm[(base+i)*4 : (base+i+1)*4])))
			silent += v * v
			v = float64(math.Float32frombits(binary.LittleEndian.Uint32(pcm[(base+1000+i)*4 : (base+1001+i)*4])))
			active += v * v
		}
		silent = math.Sqrt(silent / 600)
		active = math.Sqrt(active / 600)
		if silent > 0.003 || active < 0.03 {
			t.Fatalf("cut %d censor timing drifted: first-half RMS %.6f, second-half RMS %.6f", cut, silent, active)
		}
	}
}
