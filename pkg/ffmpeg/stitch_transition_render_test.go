package ffmpeg

import (
	"context"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This exercises xfade with inputs that differ in both raster size and frame
// rate. The target canvas is tested in landscape and portrait to catch format
// and time-base mismatches that string-level filter tests cannot find.
func TestStitchMixedSourcesRenderFadeAndFadeBlack(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping ffmpeg transition render")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	dir := t.TempDir()
	inputs := []struct {
		name, source string
	}{
		{"a.mp4", "color=c=red:s=160x90:r=25:d=1"},
		{"b.mp4", "color=c=green:s=120x160:r=30:d=1"},
		{"c.mp4", "color=c=blue:s=320x180:r=60:d=1"},
	}
	for _, input := range inputs {
		path := filepath.Join(dir, input.name)
		cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", input.source, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=1", "-shortest", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generate %s: %v\n%s", input.name, err, out)
		}
	}
	for _, canvas := range []struct{ width, height int }{{160, 90}, {90, 160}} {
		output := filepath.Join(dir, "render.mp4")
		segments := []Segment{
			{Type: SegmentClip, Input: filepath.Join(dir, "a.mp4"), Duration: time.Second, HasAudio: true},
			{Type: SegmentClip, Input: filepath.Join(dir, "b.mp4"), Duration: time.Second, HasAudio: true},
			{Type: SegmentClip, Input: filepath.Join(dir, "c.mp4"), Duration: time.Second, HasAudio: true},
		}
		transitions := []*Transition{nil, {Type: "fade_black", Duration: 300 * time.Millisecond}, {Type: "fade", Duration: 300 * time.Millisecond}}
		cmd := StitchCommandFPSStrict(segments, transitions, output, nil, nil, canvas.width, canvas.height, 24)
		if err := cmd.Run(context.Background()); err != nil {
			t.Fatalf("render %dx%d: %v\n%v", canvas.width, canvas.height, err, cmd.Build())
		}
		probe, err := Probe(context.Background(), output)
		if err != nil || probe.Width != canvas.width || probe.Height != canvas.height {
			t.Fatalf("render probe = %#v, %v; want %dx%d", probe, err, canvas.width, canvas.height)
		}
		if probe.Duration < 2.35 || probe.Duration > 2.45 {
			t.Fatalf("render duration %.3fs; want approximately 2.4s", probe.Duration)
		}
		lufs, err := MeasureIntegratedLoudness(context.Background(), output)
		if err != nil || math.IsNaN(lufs) || math.IsInf(lufs, 0) {
			t.Fatalf("rendered audio loudness=%v err=%v", lufs, err)
		}
		if canvas.width == 160 {
			// The first fade_black transition spans 0.7–1.0s on the output clock.
			pixel, sampleErr := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-ss", "0.85", "-i", output, "-frames:v", "1", "-vf", "scale=1:1", "-pix_fmt", "gray", "-f", "rawvideo", "pipe:1").Output()
			if sampleErr != nil || len(pixel) != 1 || pixel[0] > 60 {
				t.Fatalf("fade_black midpoint gray=%v err=%v; want near black", pixel, sampleErr)
			}
		}
	}
}

func TestStitchLookFadeInAndUnequalFadeBlackPixels(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping ffmpeg transition render")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	dir := t.TempDir()
	write := func(name, color string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c="+color+":s=160x90:r=24:d=1", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=1", "-shortest", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generate %s: %v\n%s", name, err, out)
		}
		return path
	}
	red, green := write("red.mp4", "red"), write("green.mp4", "green")
	sample := func(path, at string) (r, g, b int) {
		t.Helper()
		out, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-ss", at, "-i", path, "-frames:v", "1", "-vf", "scale=1:1:flags=neighbor", "-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1").Output()
		if err != nil || len(out) < 3 {
			t.Fatalf("sample %s at %s: %v (%d bytes)", path, at, err, len(out))
		}
		return int(out[0]), int(out[1]), int(out[2])
	}
	near := func(a, b int) bool { return a-b < 18 && b-a < 18 }

	graded := filepath.Join(dir, "graded.mp4")
	gradeCmd := StitchCommandFPSStrict([]Segment{
		{Type: SegmentClip, Input: red, Duration: time.Second, HasAudio: true, VideoFilters: []string{"hue=s=0"}},
		{Type: SegmentClip, Input: green, Duration: time.Second, HasAudio: true},
	}, []*Transition{{Type: "fade", In: 400 * time.Millisecond}, nil}, graded, nil, nil, 160, 90, 24, Preset264Fast()...)
	if err := gradeCmd.Run(context.Background()); err != nil {
		t.Fatalf("grade render: %v\n%s", err, strings.Join(gradeCmd.Build(), " "))
	}
	darkR, darkG, darkB := sample(graded, "0.040")
	if darkR > 45 || darkG > 45 || darkB > 45 {
		t.Fatalf("fade-in near the start = %d,%d,%d; want near black", darkR, darkG, darkB)
	}
	grayR, grayG, grayB := sample(graded, "0.700")
	if !near(grayR, grayG) || !near(grayG, grayB) || grayR < 40 {
		t.Fatalf("graded segment = %d,%d,%d; want gray", grayR, grayG, grayB)
	}
	colorR, colorG, colorB := sample(graded, "1.200")
	if colorG < colorR+40 || colorG < colorB+20 || near(colorR, colorG) {
		t.Fatalf("color neighbor = %d,%d,%d; want green", colorR, colorG, colorB)
	}

	dipped := filepath.Join(dir, "dip.mp4")
	dipCmd := StitchCommandFPSStrict([]Segment{
		{Type: SegmentClip, Input: red, Duration: time.Second, HasAudio: true},
		{Type: SegmentClip, Input: green, Duration: time.Second, HasAudio: true},
	}, []*Transition{nil, {Type: "fade_black", Duration: 800 * time.Millisecond, Out: 300 * time.Millisecond, In: 500 * time.Millisecond}}, dipped, nil, nil, 160, 90, 24, Preset264Fast()...)
	if err := dipCmd.Run(context.Background()); err != nil {
		t.Fatalf("unequal fade_black render: %v\n%s", err, strings.Join(dipCmd.Build(), " "))
	}
	midR, midG, midB := sample(dipped, "0.500")
	if midR > 40 || midG > 40 || midB > 40 {
		t.Fatalf("fade through black at the junction = %d,%d,%d; want black", midR, midG, midB)
	}
	lateR, lateG, lateB := sample(dipped, "1.050")
	if lateG < lateR+40 || lateG < lateB+20 {
		t.Fatalf("picture after unequal fade-in = %d,%d,%d; want green", lateR, lateG, lateB)
	}
}
