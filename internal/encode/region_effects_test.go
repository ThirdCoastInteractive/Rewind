package encode

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestRegionEffectGraph(t *testing.T) {
	const frameW, frameH = 320, 180
	box := func(effect, kind string) stitch.Overlay {
		return stitch.Overlay{
			ID: "region", Kind: kind, Effect: effect,
			StartUS: 0, EndUS: 1_000_000,
			X: 20, Y: 16, Width: 80, Height: 60, Opacity: 1, Amount: 12,
		}
	}
	must := func(t *testing.T, overlays []stitch.Overlay) string {
		t.Helper()
		got, err := RegionEffectGraph("0:v", overlays, frameW, frameH)
		if err != nil {
			t.Fatalf("graph: %v", err)
		}
		return got
	}
	t.Run("blur", func(t *testing.T) {
		got := must(t, []stitch.Overlay{{ID: "skip", Kind: "rectangle"}, box("blur", "rectangle")})
		if !strings.Contains(got, "gblur=sigma=") || strings.Count(got, "gblur=") != 1 {
			t.Fatalf("blur graph = %s", got)
		}
	})
	t.Run("pixelate", func(t *testing.T) {
		got := must(t, []stitch.Overlay{box("pixelate", "rectangle")})
		if !strings.Contains(got, "pixelize=") {
			t.Fatalf("pixelate graph = %s", got)
		}
	})
	t.Run("mosaic", func(t *testing.T) {
		got := must(t, []stitch.Overlay{box("mosaic", "rectangle")})
		if !strings.Contains(got, "flags=neighbor") {
			t.Fatalf("mosaic graph = %s", got)
		}
	})
	t.Run("delogo", func(t *testing.T) {
		got := must(t, []stitch.Overlay{box("delogo", "rectangle")})
		if !strings.Contains(got, "delogo=x=") {
			t.Fatalf("delogo graph = %s", got)
		}
	})
	t.Run("ellipse", func(t *testing.T) {
		got := must(t, []stitch.Overlay{box("blur", "ellipse")})
		if !strings.Contains(got, "geq=") {
			t.Fatalf("ellipse graph = %s", got)
		}
	})
	t.Run("polygon", func(t *testing.T) {
		tri := box("blur", "polygon")
		tri.Points = []stitch.Point{{X: 20, Y: 16}, {X: 100, Y: 16}, {X: 60, Y: 76}}
		got := must(t, []stitch.Overlay{tri})
		if !strings.Contains(got, "geq=") {
			t.Fatalf("polygon graph = %s", got)
		}
	})
	t.Run("keyframe", func(t *testing.T) {
		keyed := box("blur", "rectangle")
		keyed.EndUS = 2_000_000
		keyed.Keyframes = []stitch.OverlayKeyframe{{AtUS: 1_500_000, X: 40, Y: 30}}
		got := must(t, []stitch.Overlay{keyed})
		if !strings.Contains(got, "if(lt(t,") {
			t.Fatalf("keyframe graph = %s", got)
		}
	})
}

func TestRegionEffectScale(t *testing.T) {
	in := stitch.Overlay{
		X: 100, Y: 50, Width: 100, Height: 50, StartUS: 5,
		Points:    []stitch.Point{{X: 100, Y: 50}},
		Keyframes: []stitch.OverlayKeyframe{{AtUS: 10, X: 200, Y: 100}},
	}
	got := ScaleRegionOverlay(in, 200, 100, 100, 50)
	if got.X != 50 || got.Y != 25 || got.Width != 50 || got.Height != 25 {
		t.Fatalf("box = %+v", got)
	}
	if got.Points[0].X != 50 || got.Points[0].Y != 25 {
		t.Fatalf("point = %+v", got.Points[0])
	}
	if got.Keyframes[0].X != 100 || got.Keyframes[0].Y != 50 || got.Keyframes[0].AtUS != 10 || got.StartUS != 5 {
		t.Fatalf("keyframe = %+v start %d", got.Keyframes[0], got.StartUS)
	}
	if in.Points[0].X != 100 || in.Keyframes[0].X != 200 {
		t.Fatal("scaled overlay mutated the input")
	}
	same := ScaleRegionOverlay(in, 200, 100, 200, 100)
	if same.Width != 100 || same.Height != 50 || same.Points[0].X != 100 {
		t.Fatalf("unchanged = %+v", same)
	}
}

func TestPictureEffectWindowAndProxy(t *testing.T) {
	mask := stitch.Overlay{
		Kind: "polygon", Effect: "blur", Amount: 12, X: 10, Y: 20, Width: 60, Height: 40,
		Points:  []stitch.Point{{X: 10, Y: 20}, {X: 70, Y: 20}, {X: 30, Y: 60}},
		StartUS: 1_000_000, EndUS: 5_000_000,
		Keyframes: []stitch.OverlayKeyframe{{AtUS: 3_000_000, X: 110, Y: 120}, {AtUS: 4_000_000, X: 110, Y: 220}},
	}
	d := stitch.Document{Width: 640, Height: 480, Overlays: []stitch.Overlay{mask, {StartUS: 0, EndUS: 1_000_000}}}
	doc := rebaseCanonicalDocument(d, 2_000_000, 3_500_001)
	got := doc.Overlays[0]
	if len(doc.Overlays) != 1 || got.X != 60 || got.Y != 70 || got.Points[1].X != 120 || len(got.Keyframes) != 2 ||
		got.Keyframes[0].AtUS != 1_000_000 || got.Keyframes[1].AtUS != 1_500_000 || got.Keyframes[1].Y != 170 {
		t.Fatalf("clipped path: %+v", doc.Overlays)
	}
	proxy := scaledProxySnapshot(stitch.RenderSnapshot{Document: doc}, 320, 240)
	small := proxy.Document.Overlays[0]
	if small.X != 30 || small.Y != 35 || small.Amount != 6 || small.Keyframes[1].Y != 85 || small.Points[1].X != 60 {
		t.Fatalf("proxy: %+v", small)
	}
	if mask.Points[1].X != 70 || mask.Keyframes[1].Y != 220 || doc.Overlays[0].Keyframes[1].Y != 170 {
		t.Fatal("mutated source path")
	}
}

func TestPictureEffectFrameAndProxyFFmpeg(t *testing.T) {
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	snapshot := stitch.RenderSnapshot{Document: stitch.Document{Width: 160, Height: 90, Overlays: []stitch.Overlay{{
		ID: "mask", Kind: "rectangle", Effect: "blur", Visible: true, Opacity: 1, Amount: 6,
		X: 0, Y: 0, Width: 40, Height: 40, StartUS: 0, EndUS: 1_000_000,
		Keyframes: []stitch.OverlayKeyframe{{AtUS: 800_000, X: 120, Y: 0}},
	}}}}
	img := image.NewGray(image.Rect(0, 0, 160, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 160; x++ {
			img.SetGray(x, y, color.Gray{Y: uint8((x % 2) * 255)})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	if err := applyCanonicalFrameOverlays(ctx, &data, snapshot, 400_000, ""); err != nil {
		t.Fatal(err)
	}
	frame, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []int{20, 80, 140} {
		r, _, _, _ := frame.At(x, 20).RGBA()
		if (x == 80 && (r < 16000 || r > 48000)) || (x != 80 && r > 5000) {
			t.Errorf("unexpected blur at x=%d, red=%d", x, r)
		}
	}
	mp4, err := exec.CommandContext(ctx, path, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10:duration=1", "-c:v", "libx264", "-movflags", "+frag_keyframe+empty_moov", "-f", "mp4", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := applyCanonicalProxyOverlays(ctx, &mp4, snapshot, ""); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(mp4, []byte("ftyp")) {
		t.Fatal("invalid proxy output")
	}
	output := filepath.Join(t.TempDir(), "test.mp4")
	if err := os.WriteFile(output, mp4, 0600); err != nil {
		t.Fatal(err)
	}
	ctx = context.WithValue(ctx, overlayThreadLimitKey{}, 2)
	if err := applyCanonicalOverlays(ctx, output, snapshot); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(output)
	if err != nil || !bytes.Contains(data, []byte("ftyp")) || bytes.Equal(data, mp4) {
		t.Fatalf("failed to render file overlay: %v", err)
	}
}

func TestRegionEffectFFmpeg(t *testing.T) {
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not on PATH")
	}
	graph, err := RegionEffectGraph("0:v", []stitch.Overlay{
		{ID: "blur", Kind: "rectangle", Effect: "blur", X: 10, Y: 12, Width: 48, Height: 36, Opacity: 1, Amount: 12, StartUS: 0, EndUS: 1_000_000},
		{ID: "logo", Kind: "rectangle", Effect: "delogo", X: 80, Y: 30, Width: 40, Height: 24, Opacity: 1, StartUS: 0, EndUS: 1_000_000},
	}, 160, 90)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path,
		"-hide_banner", "-loglevel", "error",
		"-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1",
		"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10:duration=1",
		"-filter_complex", graph,
		"-map", "[v]",
		"-frames:v", "2",
		"-f", "null", "-",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg region graph: %v\n%s\n%s", err, graph, out)
	}
}
