//go:build integration

package encode

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// These short, in-memory pipeline fixtures exercise the final FFmpeg graph
// without the database-backed export worker or external services.
func TestCanonicalRangeAndPortraitLayoutPixels(t *testing.T) {
	bin := toolPath(t, "ffmpeg")
	probe := toolPath(t, "ffprobe")
	dir := t.TempDir()
	strip := filepath.Join(dir, "strip.mp4")
	runTool(t, bin, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c=red:s=160x90:r=10:d=1", "-f", "lavfi", "-i", "color=c=blue:s=160x90:r=10:d=1", "-filter_complex", "[0:v][1:v]concat=n=2:v=1:a=0[v]", "-map", "[v]", "-c:v", "libx264", "-pix_fmt", "yuv420p", strip)

	// Slice the canonical two-second clip to its second half. The adapter is the
	// same range/rebase path used by canonical render snapshots.
	parts, err := sliceCanonicalResolved([]stitch.ResolvedRenderSegment{{
		ID: "source", Type: "clip", VideoID: "fixture", DurationUS: 2_000_000,
	}}, 1_000_000, 2_000_000)
	if err != nil || len(parts) != 1 || parts[0].SourceInUS != 1_000_000 || parts[0].DurationUS != 1_000_000 {
		t.Fatalf("canonical range result=%+v err=%v", parts, err)
	}
	ranged := filepath.Join(dir, "range.mp4")
	segment := ffmpeg.Segment{Type: ffmpeg.SegmentClip, Input: strip, Start: time.Duration(parts[0].SourceInUS) * time.Microsecond, Duration: time.Duration(parts[0].DurationUS) * time.Microsecond}
	runTool(t, bin, ffmpeg.StitchCommandFPSStrict([]ffmpeg.Segment{segment}, []*ffmpeg.Transition{nil}, ranged, nil, nil, 160, 90, 10, ffmpeg.Preset264Fast()...).Build()...)
	meta := runTool(t, probe, "-v", "error", "-show_entries", "stream=width,height:format=duration", "-of", "default=noprint_wrappers=1", ranged)
	if !strings.Contains(meta, "width=160") || !strings.Contains(meta, "height=90") || !strings.Contains(meta, "duration=1.") {
		t.Fatalf("trimmed render metadata=%q", meta)
	}
	assertFrameColor(t, bin, ranged, filepath.Join(dir, "range.png"), 0.5, "blue")

	// Crop the left half of a red/blue source and render it into a portrait
	// canvas. The sampled center must come from the red crop.
	striped := filepath.Join(dir, "striped.mp4")
	runTool(t, bin, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c=red:s=160x90:r=10:d=1", "-vf", "drawbox=x=80:y=0:w=80:h=90:color=blue:t=fill", "-c:v", "libx264", "-pix_fmt", "yuv420p", striped)
	portrait := filepath.Join(dir, "portrait.mp4")
	layout := &ffmpeg.Layout{Mode: "single_speaker", Fit: "cover", Crops: []ffmpeg.LayoutCrop{{X: 0, Y: 0, Width: .5, Height: 1}}}
	portraitSeg := ffmpeg.Segment{Type: ffmpeg.SegmentClip, Input: striped, Duration: time.Second, Layout: layout}
	runTool(t, bin, ffmpeg.StitchCommandFPSStrict([]ffmpeg.Segment{portraitSeg}, []*ffmpeg.Transition{nil}, portrait, nil, nil, 90, 160, 10, ffmpeg.Preset264Fast()...).Build()...)
	meta = runTool(t, probe, "-v", "error", "-show_entries", "stream=width,height", "-of", "default=noprint_wrappers=1", portrait)
	if !strings.Contains(meta, "width=90") || !strings.Contains(meta, "height=160") {
		t.Fatalf("portrait render metadata=%q", meta)
	}
	assertFrameColor(t, bin, portrait, filepath.Join(dir, "portrait.png"), .5, "red")
}

func TestCanonicalSegmentTransitionRenderedPixels(t *testing.T) {
	bin := toolPath(t, "ffmpeg")
	probe := toolPath(t, "ffprobe")
	dir := t.TempDir()
	red, blue := filepath.Join(dir, "red.mp4"), filepath.Join(dir, "blue.mp4")
	for _, item := range []struct{ path, color string }{{red, "red"}, {blue, "blue"}} {
		runTool(t, bin, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c="+item.color+":s=120x80:r=10:d=1", "-c:v", "libx264", "-pix_fmt", "yuv420p", item.path)
	}
	output := filepath.Join(dir, "transition.mp4")
	segments := []ffmpeg.Segment{
		{Type: ffmpeg.SegmentClip, Input: red, Duration: time.Second},
		{Type: ffmpeg.SegmentClip, Input: blue, Duration: time.Second},
	}
	transitions := []*ffmpeg.Transition{nil, {Type: "fade", Duration: 500 * time.Millisecond}}
	runTool(t, bin, ffmpeg.StitchCommandFPSStrict(segments, transitions, output, nil, nil, 120, 80, 10, ffmpeg.Preset264Fast()...).Build()...)
	meta := runTool(t, probe, "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1", output)
	if !strings.Contains(meta, "duration=1.5") {
		t.Fatalf("transition duration=%q, want 1.5 seconds", meta)
	}
	blended := false
	for _, at := range []string{"0.6", "0.7", "0.8", "0.9"} {
		frame := filepath.Join(dir, "transition-"+at+".png")
		runTool(t, bin, "-hide_banner", "-loglevel", "error", "-y", "-ss", at, "-i", output, "-frames:v", "1", frame)
		f, err := os.Open(frame)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		r, g, b, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
		if r > 10000 && b > 10000 && g < 15000 {
			blended = true
			break
		}
	}
	if !blended {
		t.Fatal("no sampled transition frame contained both red and blue")
	}
}

func TestCanonicalBoldCaptionExplicitOutlinePixelEffect(t *testing.T) {
	bin := toolPath(t, "ffmpeg")
	dir := t.TempDir()
	input := filepath.Join(dir, "blue.mp4")
	runTool(t, bin, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c=blue:s=300x180:r=10:d=1", "-c:v", "libx264", "-pix_fmt", "yuv420p", input)
	measureDark := func(name string, width float64) int {
		doc := stitch.Document{Width: 300, Height: 180, Captions: []stitch.Caption{{
			ID: "bold", Text: "BOLD", StartUS: 0, EndUS: 1_000_000,
			Style: stitch.CaptionStyle{Font: "Consolas", FontSize: 44, Color: "#ffffff", Bold: true, OutlineColor: "#000000", OutlineWidth: width, PositionSet: true, X: 150, Y: 90},
		}}}
		ass, err := CompileCanonicalCaptions(doc, "ass", false)
		if err != nil {
			t.Fatal(err)
		}
		sidecar := filepath.Join(dir, name+".ass")
		if err := os.WriteFile(sidecar, []byte(ass), 0o600); err != nil {
			t.Fatal(err)
		}
		output := filepath.Join(dir, name+".mp4")
		filterPath := strings.ReplaceAll(filepath.ToSlash(sidecar), ":", `\:`)
		filter := "subtitles=filename='" + strings.ReplaceAll(filterPath, "'", "\\'") + "'"
		runTool(t, bin, "-hide_banner", "-loglevel", "error", "-y", "-i", input, "-vf", filter, "-c:v", "libx264", "-pix_fmt", "yuv420p", output)
		frame := filepath.Join(dir, name+".png")
		runTool(t, bin, "-hide_banner", "-loglevel", "error", "-y", "-ss", "0.5", "-i", output, "-frames:v", "1", frame)
		f, err := os.Open(frame)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		dark := 0
		for y := 30; y < 150; y++ {
			for x := 50; x < 250; x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				if r < 15000 && g < 15000 && b < 15000 {
					dark++
				}
			}
		}
		return dark
	}
	withOutline := measureDark("outlined", 8)
	withoutOutline := measureDark("no-outline", 0)
	if withOutline < withoutOutline+40 {
		t.Fatalf("outline pixels did not change as expected: width8=%d width0=%d", withOutline, withoutOutline)
	}
}

func assertFrameColor(t *testing.T, bin, video, frame string, at float64, want string) {
	t.Helper()
	runTool(t, bin, "-hide_banner", "-loglevel", "error", "-y", "-ss", strings.TrimSpace(strings.TrimRight(strings.TrimRight(time.Duration(at*float64(time.Second)).String(), "0"), ".")), "-i", video, "-frames:v", "1", frame)
	f, err := os.Open(frame)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
	switch want {
	case "red":
		if r < 30000 || g > 12000 || b > 12000 {
			t.Fatalf("center pixel=(%d,%d,%d), want red", r, g, b)
		}
	case "blue":
		if b < 30000 || r > 12000 || g > 12000 {
			t.Fatalf("center pixel=(%d,%d,%d), want blue", r, g, b)
		}
	default:
		t.Fatalf("unknown expected color %q", want)
	}
}
