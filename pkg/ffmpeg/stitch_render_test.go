package ffmpeg

import (
	"bytes"
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/utils/crops"
)

func TestStitch511CroppedCuts(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dir := t.TempDir()
	source := filepath.Join(dir, "single source's video.nut")
	gen := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=64x32:rate=25:duration=1", "-f", "lavfi", "-i", "sine=frequency=450:sample_rate=48000:duration=1", "-c:v", "ffv1", "-c:a", "pcm_s16le", source)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("source: %v %s", err, out)
	}
	segs := make([]Segment, 511)
	for i := range segs {
		segs[i] = Segment{Type: SegmentClip, Input: source, Start: time.Duration(i%2) * 400 * time.Millisecond, Duration: 80 * time.Millisecond, HasAudio: true,
			Crops: crops.CropArray{{ID: "camera", X: float64(i%2) / 2, Width: .5, Height: 1}},
			Shots: crops.ShotList{{CropID: "camera", End: .08}},
		}
	}
	opts := []Option{VideoCodec("libx264"), Preset("ultrafast"), CRF(0), AudioCodec("pcm_f32le"), ExportThreads(2)}
	decode := func(path string) []byte {
		t.Helper()
		data, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", path, "-map", "0:v", "-pix_fmt", "yuv420p", "-f", "rawvideo", "pipe:1").Output()
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	reference := filepath.Join(dir, "reference.nut")
	if err := StitchCommandFPSStrict(segs[:2], nil, reference, []string{"vflip"}, nil, 32, 32, 25, opts...).Run(ctx); err != nil {
		t.Fatal(err)
	}
	want := decode(reference)
	const cutBytes = 2 * 32 * 32 * 3 / 2
	if len(want) != 2*cutBytes || bytes.Equal(want[:cutBytes], want[cutBytes:]) {
		t.Fatal("fixture must have distinct cropped shots")
	}
	dest := filepath.Join(dir, "stress.nut")
	starts := 0
	err := RunStitchExport(ctx, segs, nil, dest, []string{"vflip"}, nil, 32, 32, 25, true, func(*Process) error { starts++; return nil }, nil, opts...)
	if err != nil {
		t.Fatal(err)
	}
	if starts != (len(segs)+stitchBatchSize-1)/stitchBatchSize+1 {
		t.Fatalf("unexpected number of processes: %d", starts)
	}
	got := decode(dest)
	if len(got) != len(segs)*cutBytes {
		t.Fatalf("got %d frames, want %d", len(got)/(cutBytes/2), 2*len(segs))
	}
	for i := range segs {
		if !bytes.Equal(got[i*cutBytes:(i+1)*cutBytes], want[i%2*cutBytes:(i%2+1)*cutBytes]) {
			t.Fatalf("wrong frames at cut %d", i)
		}
	}
	samples, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", dest, "-map", "0:a", "-ac", "1", "-ar", "48000", "-f", "f32le", "pipe:1").Output()
	if err != nil || math.Abs(float64(len(samples)/4-len(segs)*3840)) > 1 {
		t.Fatalf("audio: %d samples, %v", len(samples)/4, err)
	}
	if paths, _ := filepath.Glob(filepath.Join(dir, ".stitch-parts-*")); len(paths) != 0 {
		t.Fatalf("scratch left behind: %v", paths)
	}
}

func TestLargeFilterGraphSpillsAndCleansUp(t *testing.T) {
	graph := strings.Repeat("null,", 40000) + "null"
	args, cleanup, err := fileBackedGraphs([]string{"-filter_complex", graph, "out.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(args) != 3 || args[0] != "-filter_complex_script" || len(args[1]) > 1024 {
		t.Fatalf("unexpected graph arguments")
	}
	b, err := os.ReadFile(args[1])
	if err != nil || string(b) != graph {
		t.Fatal("graph contents changed")
	}
	cleanup()
	if _, err := os.Stat(args[1]); !os.IsNotExist(err) {
		t.Fatalf("graph still exists: %v", err)
	}
}

func TestLargeStitchKeepsTimelineTiming(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	help, err := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-h", "filter=amix").Output()
	if err == nil && !bytes.Contains(help, []byte("normalize")) {
		t.Skip("split-audio renders require amix normalize (included in the worker image)")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "source.nut")
	gen := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=32x32:r=25:d=1", "-f", "lavfi", "-i", "sine=frequency=415:sample_rate=48000:duration=1", "-c:v", "ffv1", "-c:a", "pcm_s16le", source)
	if msg, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("source %v: %s", err, msg)
	}
	segs := make([]Segment, 35)
	for i := range segs {
		segs[i] = Segment{Type: SegmentClip, Input: source, HasAudio: true, Start: time.Duration(i%4) * 120 * time.Millisecond, Duration: 120 * time.Millisecond}
	}
	opts := []Option{VideoCodec("libx264"), Preset("ultrafast"), CRF(0), AudioCodec("pcm_f32le"), ExportThreads(1), WithMixLanes([]MixLane{{Input: source, At: 2 * time.Second, Duration: 300 * time.Millisecond, SourceIn: 400 * time.Millisecond, HasAudio: true, HasVideo: true, FullFrame: true, Opacity: .75}})}
	renderFPS := 25.0
	compare := func(t *testing.T, segments []Segment, transitions []*Transition) {
		t.Helper()
		// Give each render comparison its own deadline, independent of earlier cases.
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		ref, dest := filepath.Join(t.TempDir(), "reference.nut"), filepath.Join(t.TempDir(), "export.nut")
		if err := StitchCommandFPSStrict(segments, transitions, ref, nil, nil, 32, 32, renderFPS, opts...).Run(ctx); err != nil {
			t.Fatal(err)
		}
		if err := RunStitchExport(ctx, segments, transitions, dest, nil, nil, 32, 32, renderFPS, true, nil, nil, opts...); err != nil {
			t.Fatal(err)
		}
		if paths, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), ".stitch-*")); len(paths) != 0 {
			t.Fatalf("render scratch left behind: %v", paths)
		}
		for _, stream := range []struct{ pad, format string }{{"0:v", "rawvideo"}, {"0:a", "f32le"}} {
			decode := func(path string) []byte {
				data, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", path, "-map", stream.pad, "-f", stream.format, "pipe:1").Output()
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			got, want := decode(dest), decode(ref)
			if len(want) == 0 || !bytes.Equal(got, want) {
				at := 0
				for at < len(got) && at < len(want) && got[at] == want[at] {
					at++
				}
				t.Errorf("%s differs from original at byte %d (%d vs %d bytes)", stream.pad, at, len(got), len(want))
			}
		}
	}
	t.Run("split sound and overlapping lane", func(t *testing.T) {
		split := append([]Segment(nil), segs...)
		split[4].AudioSplit = true
		split[4].AudioAt = 2950 * time.Millisecond
		split[4].AudioStart = 330 * time.Millisecond
		split[4].AudioDuration = 250 * time.Millisecond
		compare(t, split, nil)
	})
	t.Run("fractional fades across batches", func(t *testing.T) {
		fades := make([]*Transition, len(segs))
		for _, i := range []int{5, 16, 17, 32} {
			fades[i] = &Transition{Type: "fade", Duration: 60 * time.Millisecond}
		}
		compare(t, segs, fades)
	})
	t.Run("dense transitions spill without changing frames or samples", func(t *testing.T) {
		longer := append([]Segment(nil), segs...)
		for i := range longer {
			longer[i].Duration = 800 * time.Millisecond
			longer[i].Start = 0
		}
		fades := make([]*Transition, len(segs))
		for i := 1; i < len(fades); i++ {
			fades[i] = &Transition{Type: "fade", Duration: 140 * time.Millisecond}
		}
		compare(t, longer, fades)
		renderFPS = 30000.0 / 1001
		compare(t, longer, fades)
		renderFPS = 25
		if paths, _ := filepath.Glob(filepath.Join(dir, ".stitch-transitions-*")); len(paths) != 0 {
			t.Fatalf("transition scratch left behind: %v", paths)
		}
	})
	t.Run("subframe transition prefix keeps original empty-stream behavior", func(t *testing.T) {
		fades := make([]*Transition, len(segs))
		for i := 1; i < len(fades); i++ {
			fades[i] = &Transition{Type: "fade", Duration: 60 * time.Millisecond}
		}
		compare(t, segs, fades)
	})
}
