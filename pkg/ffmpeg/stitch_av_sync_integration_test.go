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

// Cuts that do not end on a frame used to emit one extra video frame while
// audio was trimmed to the quantized duration. Concatenation walked the
// picture behind the sound by that frame at every such cut.
func TestStitchExportKeepsPictureWithSoundAcrossCuts(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mp4")
	fixture := exec.CommandContext(ctx, ffmpegPath,
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "color=c=black:s=64x64:r=60:d=20",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000:duration=20",
		"-filter_complex", `[0:v]drawbox=c=white:t=fill:enable='lt(mod(t-0.37\,2)\,0.03)'[v];[1:a]volume=0:enable='gte(mod(t-0.37\,2)\,0.03)'[a]`,
		"-map", "[v]", "-map", "[a]",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-g", "120", "-keyint_min", "120",
		"-c:a", "aac", "-ar", "48000", "-ac", "2", "-b:a", "128k",
		source)
	if out, err := fixture.CombinedOutput(); err != nil {
		t.Fatalf("generate source fixture: %v (%s)", err, out)
	}

	const cuts = 8
	segments := make([]Segment, cuts)
	for i := range segments {
		segments[i] = Segment{
			Type:     SegmentClip,
			Input:    source,
			Start:    time.Duration(float64(370*time.Millisecond) + float64(i)*float64(2*time.Second)),
			Duration: 1910 * time.Millisecond,
			HasAudio: true,
		}
	}
	output := filepath.Join(dir, "stitched.mkv")
	cmd := StitchCommandFPSStrict(segments, nil, output, nil, nil, 64, 64, 30,
		VideoCodec("libx264"), Preset("ultrafast"), CRF(30), PixelFormat("yuv420p"), AudioCodec("pcm_s16le"))
	if err := cmd.Run(ctx); err != nil {
		t.Fatalf("render cuts: %v", err)
	}

	flashes := flashTimes(t, ctx, ffmpegPath, output)
	clicks := clickTimes(t, ctx, ffmpegPath, output)
	if len(flashes) != cuts || len(clicks) != cuts {
		t.Fatalf("markers: %d flashes %v, %d clicks %v", len(flashes), flashes, len(clicks), clicks)
	}
	for i := range flashes {
		delta := flashes[i] - clicks[i]
		if math.Abs(delta) > 0.05 {
			t.Errorf("cut %d picture/sound delta %+.3fs (flash %.3f click %.3f)", i, delta, flashes[i], clicks[i])
		}
	}
	growth := (flashes[cuts-1] - clicks[cuts-1]) - (flashes[0] - clicks[0])
	if math.Abs(growth) > 0.05 {
		t.Fatalf("picture walked %+.3fs away from the sound across %d cuts", growth, cuts)
	}
}

func flashTimes(t *testing.T, ctx context.Context, ffmpegPath, path string) []float64 {
	t.Helper()
	raw, err := exec.CommandContext(ctx, ffmpegPath, "-hide_banner", "-loglevel", "error", "-i", path,
		"-an", "-vf", "scale=1:1,format=gray", "-f", "rawvideo", "pipe:1").Output()
	if err != nil {
		t.Fatalf("decode video: %v", err)
	}
	var times []float64
	for i := 0; i < len(raw); {
		if raw[i] > 80 {
			times = append(times, float64(i)/30)
			for i < len(raw) && raw[i] > 40 {
				i++
			}
			continue
		}
		i++
	}
	return times
}

func clickTimes(t *testing.T, ctx context.Context, ffmpegPath, path string) []float64 {
	t.Helper()
	raw, err := exec.CommandContext(ctx, ffmpegPath, "-hide_banner", "-loglevel", "error", "-i", path,
		"-vn", "-ac", "1", "-ar", "48000", "-f", "s16le", "pipe:1").Output()
	if err != nil {
		t.Fatalf("decode audio: %v", err)
	}
	const rate = 48000
	var times []float64
	for i := 0; i+1 < len(raw); {
		sample := int16(binary.LittleEndian.Uint16(raw[i : i+2]))
		if sample > 8000 || sample < -8000 {
			times = append(times, float64(i/2)/rate)
			i += rate / 5 * 2
			continue
		}
		i += 2
	}
	return times
}
