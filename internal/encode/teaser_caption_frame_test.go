package encode

import (
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestCanonicalTeaserBoldCaptionFrame(t *testing.T) {
	ffmpeg := fixtureTool(t, "ffmpeg")
	d := stitch.Document{Version: stitch.CurrentVersion, FPS: 30, Width: 1080, Height: 1920, Segments: []stitch.Segment{{ID: "title", Type: "title", DurationUS: 2000000}}, Captions: []stitch.Caption{{ID: "cap", SegmentID: "title", Text: "VISIBLE BOLD", StartUS: 0, EndUS: 2000000}}}
	size, outline, bold := 64.0, 6.0, true
	styled, err := stitch.StyleTeaserCaptions(d, stitch.TeaserCaptionOptions{Font: "Tomorrow", FontSize: &size, Bold: &bold, OutlineWidth: &outline, OutlineColor: "#000000"})
	if err != nil {
		t.Fatal(err)
	}
	d.Captions = styled.Captions
	snapshot, err := stitch.BuildRenderSnapshot(d, stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	fontDir, err := writeSnapshotFonts(snapshot.Fonts)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(fontDir)
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{`\fnTomorrow`, `\fs64`, `\b1`, `\bord6`} {
		if !strings.Contains(ass, tag) {
			t.Fatalf("style missing %s", tag)
		}
	}
	if err := os.WriteFile(filepath.Join(fontDir, "captions.ass"), []byte(ass), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(ffmpeg, "-hide_banner", "-f", "lavfi", "-i", "color=c=0x303030:s=1080x1920:r=1:d=2", "-vf", "ass=captions.ass:fontsdir=.", "-ss", "1", "-frames:v", "1", "-threads", "1", "-y", "caption.png")
	cmd.Dir = fontDir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("caption frame: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "Tomorrow-Bold") {
		t.Fatalf("bold font was not selected:\n%s", output)
	}
	file, err := os.Open(filepath.Join(fontDir, "caption.png"))
	if err != nil {
		t.Fatal(err)
	}
	image, err := png.Decode(file)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	white, black := 0, 0
	for y := 0; y < image.Bounds().Dy(); y++ {
		for x := 0; x < image.Bounds().Dx(); x++ {
			r, g, b, _ := image.At(x, y).RGBA()
			if r > 50000 && g > 50000 && b > 50000 {
				white++
			}
			if r < 5000 && g < 5000 && b < 5000 {
				black++
			}
		}
	}
	if white == 0 || black == 0 {
		t.Fatalf("caption text/black outline missing: white=%d black=%d", white, black)
	}
	if dest := os.Getenv("REWIND_CAPTION_PREVIEW_DIR"); dest != "" {
		data, err := os.ReadFile(filepath.Join(fontDir, "caption.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dest, "teaser-tomorrow-bold-64-outline-6.png"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBundledCaptionFontGlyphWidthsRender(t *testing.T) {
	ffmpeg := fixtureTool(t, "ffmpeg")
	widths := map[string]int{}
	for _, family := range []string{"Anton", "Bebas Neue", "Montserrat ExtraBold"} {
		bold := false
		d := stitch.Document{Version: stitch.CurrentVersion, FPS: 30, Width: 640, Height: 360, Segments: []stitch.Segment{{ID: "title", Type: "title", DurationUS: 2_000_000}}, Captions: []stitch.Caption{{ID: "cap", SegmentID: "title", Text: "MMMMMMMM", StartUS: 0, EndUS: 2_000_000, Style: stitch.CaptionStyle{Font: family, FontSize: 80, Bold: bold, Color: "#ffffff", X: 320, Y: 180}}}}
		snapshot, err := stitch.BuildRenderSnapshot(d, stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
		if err != nil {
			t.Fatal(err)
		}
		fontDir, err := writeSnapshotFonts(snapshot.Fonts)
		if err != nil {
			t.Fatal(err)
		}
		ass, err := CompileCanonicalCaptions(d, "ass", false)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(fontDir, "captions.ass"), []byte(ass), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "verbose", "-f", "lavfi", "-i", "color=c=0x303030:s=640x360:r=1:d=2", "-vf", "ass=captions.ass:fontsdir=.", "-frames:v", "1", "-threads", "1", "-y", "caption.png")
		cmd.Dir = fontDir
		output, err := cmd.CombinedOutput()
		if err != nil {
			os.RemoveAll(fontDir)
			t.Fatalf("render %s: %v\n%s", family, err, output)
		}
		selectedFace := family
		if family == "Montserrat ExtraBold" {
			selectedFace = "MontserratExtraBold-Regular"
		}
		if !strings.Contains(string(output), selectedFace) {
			os.RemoveAll(fontDir)
			t.Fatalf("renderer did not select %s: %s", family, output)
		}
		f, err := os.Open(filepath.Join(fontDir, "caption.png"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		f.Close()
		os.RemoveAll(fontDir)
		if err != nil {
			t.Fatal(err)
		}
		minX, maxX := img.Bounds().Dx(), -1
		for y := 0; y < img.Bounds().Dy(); y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				if r > 50000 && g > 50000 && b > 50000 {
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
				}
			}
		}
		if maxX < minX {
			t.Fatalf("%s rendered no glyph pixels", family)
		}
		widths[family] = maxX - minX + 1
	}
	if widths["Anton"] == widths["Bebas Neue"] {
		t.Fatalf("font renderer produced same glyph width for two bundled faces: %v", widths)
	}
}

func TestWordHighlightBoxRendersBehindActiveRepeatedWord(t *testing.T) {
	ffmpeg := fixtureTool(t, "ffmpeg")
	d := stitch.Document{Version: stitch.CurrentVersion, FPS: 30, Width: 640, Height: 360, Segments: []stitch.Segment{{ID: "title", Type: "title", DurationUS: 2_000_000}}, Captions: []stitch.Caption{{
		ID: "cap", SegmentID: "title", Text: "go go", StartUS: 0, EndUS: 2_000_000, Alignment: "valid",
		Words: []stitch.Word{{Text: "go", StartUS: 0, EndUS: 1_000_000}, {Text: "go", StartUS: 1_000_000, EndUS: 2_000_000}},
		Style: stitch.CaptionStyle{Font: "Anton", FontSize: 48, Color: "#ffffff", X: 320, Y: 180, WordHighlight: true, HighlightMode: "box", HighlightBG: "#ff00ff", LetterSpacing: 2},
	}}}
	ass, err := CompileCanonicalCaptions(d, "ass", false)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "captions.ass"), []byte(ass), 0600); err != nil {
		t.Fatal(err)
	}
	framePath := filepath.Join(dir, "frame.png")
	cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=0x303030:s=640x360:r=1:d=2", "-vf", "ass=captions.ass", "-ss", "1", "-frames:v", "1", "-threads", "1", "-y", framePath)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("render highlighted frame: %v\n%s", err, output)
	}
	f, err := os.Open(framePath)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	minX, maxX, minY, maxY := img.Bounds().Dx(), -1, img.Bounds().Dy(), -1
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if r > 60000 && g < 3000 && b > 60000 {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX {
		t.Fatal("active word box color was not rendered")
	}
	style := d.Captions[0].Style
	fs := style.FontSize
	textW := captionTextWidth(style, "go go", fs)
	prefixW := captionTextWidth(style, "go ", fs)
	expectedMinX := int(320 - textW/2 + prefixW - fs*.08 + 0.5)
	expectedMaxX := int(float64(expectedMinX) + captionTextWidth(style, "go", fs) + fs*.16 + 0.5)
	if minX < expectedMinX-3 || minX > expectedMinX+3 || maxX < expectedMaxX-3 || maxX > expectedMaxX+3 {
		t.Fatalf("rendered active repeated-word box x=[%d,%d], expected approximately [%d,%d] from font advances", minX, maxX, expectedMinX, expectedMaxX)
	}
	if minY < 140 || maxY > 210 {
		t.Fatalf("highlight box appears on wrong caption row: y=[%d,%d]", minY, maxY)
	}
	if dest := os.Getenv("REWIND_CAPTION_PREVIEW_DIR"); dest != "" {
		if err := os.MkdirAll(dest, 0700); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(framePath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dest, "caption-highlight-box.png"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
