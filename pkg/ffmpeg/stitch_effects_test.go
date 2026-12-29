package ffmpeg

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Decode lossless output so a held or reversed frame must match the original
// picture exactly. This also catches a one-frame drift at either splice.
func TestTimedEffectRendering(t *testing.T) {
	filters, err := exec.Command("ffmpeg", "-hide_banner", "-filters").CombinedOutput()
	if err != nil || !bytes.Contains(filters, []byte(" segment ")) {
		t.Skip("requires the FFmpeg segment filter used by Rewind")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dir := t.TempDir()
	source := filepath.Join(dir, "source.nut")
	generate := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=96x64:rate=20:duration=2", "-f", "lavfi", "-i", "sine=frequency=400:duration=2", "-pix_fmt", "yuv420p", "-c:v", "ffv1", "-c:a", "pcm_s16le", source)
	if log, err := generate.CombinedOutput(); err != nil {
		t.Fatalf("generate source: %v %s", err, log)
	}
	decode := func(path, stream, format string) []byte {
		t.Helper()
		b, err := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-i", path, "-map", stream, "-f", format, "pipe:1").Output()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	render := func(t *testing.T, name string, option Option) (picture, audio []byte) {
		t.Helper()
		path := filepath.Join(dir, name+".nut")
		seg := Segment{Type: SegmentClip, Input: source, Duration: 2 * time.Second, HasAudio: true}
		cmd := StitchCommandFPSStrict([]Segment{seg}, nil, path, nil, nil, 96, 64, 20, VideoCodec("ffv1"), AudioCodec("pcm_s16le"), option, ExportThreads(1))
		result := cmd.RunCapture(ctx)
		if result.Err != nil {
			t.Fatalf("%s: %v %s", name, result.Err, result.Logs)
		}
		return decode(path, "0:v", "rawvideo"), decode(path, "0:a", "s16le")
	}
	want, sound := render(t, "plain", WithTimedEffects(nil, 0, 0))
	const frame = 96 * 64 * 3 / 2
	if len(want) != 40*frame {
		t.Fatalf("fixture has %d frames", len(want)/frame)
	}
	for _, p := range StitchEffectPresets() {
		t.Run(p.Kind, func(t *testing.T) {
			got, audio := render(t, p.Kind, WithTimedEffects([]TimedEffect{{ID: "test", Kind: p.Kind, StartUS: 500000, EndUS: 1000000}}, 0, 0))
			if len(got) != len(want) || !bytes.Equal(got[:10*frame], want[:10*frame]) || !bytes.Equal(got[20*frame:], want[20*frame:]) || !bytes.Equal(audio, sound) {
				t.Fatalf("splice changed: got %d frames, audio matches %t", len(got)/frame, bytes.Equal(audio, sound))
			}
			if bytes.Equal(got[10*frame:20*frame], want[10*frame:20*frame]) {
				t.Fatal("effect left the moving picture unchanged")
			}
			for i := 0; i < 10; i++ {
				var original int
				switch p.Kind {
				case "freeze":
					original = 10
				case "reverse":
					original = 19 - i
				case "rewind_stutter":
					original = 13 - i%4
				default:
					return
				}
				if !bytes.Equal(got[(10+i)*frame:(11+i)*frame], want[original*frame:(original+1)*frame]) {
					t.Fatalf("output frame %d should show frame %d", 10+i, original)
				}
			}
		})
	}
	t.Run("range inside reverse", func(t *testing.T) {
		reverse := []TimedEffect{{ID: "reverse", Kind: "reverse", StartUS: 0, EndUS: 2_000_000}}
		got, audio := render(t, "range", WithTimedEffects(reverse, 500_000, 100_000))
		if len(got) != 2*frame || !bytes.Equal(got[:frame], want[29*frame:30*frame]) || !bytes.Equal(got[frame:], want[28*frame:29*frame]) || len(audio)*20 != len(sound) {
			t.Fatalf("incorrect partial reverse: %d video bytes and %d audio bytes", len(got), len(audio))
		}
	})
	t.Run("last frame and adjacent effects", func(t *testing.T) {
		got, audio := render(t, "adjacent", WithTimedEffects([]TimedEffect{{ID: "hold", Kind: "freeze", StartUS: 1_850_000, EndUS: 1_950_000}, {ID: "pop", Kind: "negative", StartUS: 1_950_000, EndUS: 2_000_000}}, 0, 0))
		if len(got) != len(want) || !bytes.Equal(audio, sound) || !bytes.Equal(got[38*frame:39*frame], want[37*frame:38*frame]) || bytes.Equal(got[39*frame:], want[39*frame:]) {
			t.Fatal("incorrect adjacent effects at project end")
		}
	})
}
