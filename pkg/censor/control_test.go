package censor

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestToneControlReplacesOnlyMarkedSamples(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	path := filepath.Join(t.TempDir(), "control.flac")
	spans := []Span{{Start: .5, End: .8}, {Start: .7, End: 1.1}, {Start: 1.5, End: 1.6}}
	if err := WriteToneControl(context.Background(), path, spans, 2, 1000); err != nil {
		t.Fatal(err)
	}
	graph := "[1:a]asplit=2[cm][ct];[cm]pan=stereo|c0=-1*c0|c1=-1*c0[mask];[ct]pan=stereo|c0=c1|c1=c1[tone];[0:a][mask]amultiply[duck];[duck][tone]amix=inputs=2:duration=first:dropout_transition=0,volume=2[out]"
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "aevalsrc=0.25|0.25:s=48000:d=2", "-i", path, "-filter_complex", graph, "-map", "[out]", "-f", "f32le", "-acodec", "pcm_f32le", "pipe:1")
	raw, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			t.Fatalf("render: %v: %s", err, e.Stderr)
		}
		t.Fatalf("render: %v", err)
	}
	old := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "aevalsrc=0.25|0.25:s=48000:d=2", "-af", ToneFilter(ForAudio(spans), 1000), "-f", "f32le", "-acodec", "pcm_f32le", "pipe:1")
	baseline, err := old.Output()
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}
	if len(raw) != len(baseline) {
		t.Fatalf("lengths differ: %d and %d", len(raw), len(baseline))
	}
	for i := 0; i < len(raw); i += 4 {
		sample := i / 8
		// FFmpeg's floating-point t can place a boundary one sample either
		// side of its decimal timestamp; the control uses exact sample indices.
		if math.Abs(float64(sample-24000)) <= 2 || math.Abs(float64(sample-52800)) <= 2 || math.Abs(float64(sample-72000)) <= 2 || math.Abs(float64(sample-76800)) <= 2 {
			continue
		}
		got := math.Float32frombits(binary.LittleEndian.Uint32(raw[i:]))
		want := math.Float32frombits(binary.LittleEndian.Uint32(baseline[i:]))
		if math.Abs(float64(got-want)) > .0001 {
			t.Fatalf("sample %d differs: got %g want %g", i/4, got, want)
		}
	}
	for _, sample := range []int{100, 23999, 24000, 24001, 30001, 52799, 52800, 52801, 71999, 72000, 76800, 76801, 90000} {
		got := math.Float32frombits(binary.LittleEndian.Uint32(raw[sample*8:]))
		sec := float64(sample) / 48000
		want := .25
		if (sec >= .5 && sec <= 1.1) || (sec >= 1.5 && sec <= 1.6) {
			want = .075 * math.Sin(2*math.Pi*1000*sec)
		}
		if math.Abs(float64(got)-want) > .0001 {
			t.Fatalf("sample %d at %.6f: got %.6f want %.6f", sample, sec, got, want)
		}
	}
}

func TestToneControlPerformance(t *testing.T) {
	if os.Getenv("REWIND_CENSOR_BENCH") == "" {
		t.Skip("optional performance check")
	}
	spans := make([]Span, 130)
	for i := range spans {
		spans[i] = Span{Start: float64(i) * .9, End: float64(i)*.9 + .25}
	}
	path := filepath.Join(t.TempDir(), "control.flac")
	started := time.Now()
	if err := WriteToneControl(context.Background(), path, spans, 8, 1000); err != nil {
		t.Fatal(err)
	}
	prepare := time.Since(started)
	base := []string{"-v", "error", "-f", "lavfi", "-i", "aevalsrc=0.25|0.25:s=48000:d=8"}
	started = time.Now()
	cmd := exec.Command("ffmpeg", append(base, "-af", ToneFilter(spans, 1000), "-f", "null", "-")...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("old: %v %s", err, output)
	}
	old := time.Since(started)
	graph := "[1:a]asplit=2[cm][ct];[cm]pan=stereo|c0=-1*c0|c1=-1*c0[mask];[ct]pan=stereo|c0=c1|c1=c1[tone];[0:a][mask]amultiply[duck];[duck][tone]amix=inputs=2:duration=first:dropout_transition=0,volume=2[out]"
	started = time.Now()
	cmd = exec.Command("ffmpeg", append(base, "-i", path, "-filter_complex", graph, "-map", "[out]", "-f", "null", "-")...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("new: %v %s", err, output)
	}
	t.Logf("8s audio, 130 intervals: old=%v prepared=%v render=%v", old, prepare, time.Since(started))
}

func TestLongToneControlPreparation(t *testing.T) {
	if os.Getenv("REWIND_CENSOR_BENCH") == "" {
		t.Skip("optional performance check")
	}
	path := filepath.Join(t.TempDir(), "long.flac")
	spans := make([]Span, 130)
	for i := range spans {
		spans[i] = Span{Start: float64(i) * 4.5, End: float64(i)*4.5 + .3}
	}
	start := time.Now()
	if err := WriteToneControl(context.Background(), path, spans, 600, 1000); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("600 seconds, 130 intervals: preparation=%v file=%d bytes", time.Since(start), info.Size())
}
