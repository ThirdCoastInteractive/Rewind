package poster

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComposeScalesAndCrops(t *testing.T) {
	red := solid(8, 8, color.RGBA{R: 255, A: 255})
	blue := solid(8, 8, color.RGBA{B: 255, A: 255})
	out, err := Compose([]image.Image{red, blue}, nil, nil, Style{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Bounds().Dx() != Width || out.Bounds().Dy() != Height {
		t.Fatalf("size %v", out.Bounds())
	}
	if !near(out.RGBAAt(20, 20), 255, 0, 0) || !near(out.RGBAAt(700, 20), 0, 0, 255) {
		t.Fatalf("left %v right %v", out.RGBAAt(20, 20), out.RGBAAt(700, 20))
	}

	split := solid(4, 2, color.RGBA{A: 255})
	for y := 0; y < 2; y++ {
		split.SetRGBA(0, y, color.RGBA{R: 255, A: 255})
		split.SetRGBA(1, y, color.RGBA{R: 255, A: 255})
		split.SetRGBA(2, y, color.RGBA{G: 255, A: 255})
		split.SetRGBA(3, y, color.RGBA{G: 255, A: 255})
	}
	cropped, err := Compose([]image.Image{split}, []*Crop{{X: 2, Y: 0, W: 2, H: 2}}, nil, Style{})
	if err != nil {
		t.Fatal(err)
	}
	if !near(cropped.RGBAAt(40, 40), 0, 255, 0) || !near(cropped.RGBAAt(1200, 400), 0, 255, 0) {
		t.Fatalf("crop %v %v", cropped.RGBAAt(40, 40), cropped.RGBAAt(1200, 400))
	}
}

func TestWritePNGKeepsSiblings(t *testing.T) {
	dir := t.TempDir()
	sibling := filepath.Join(dir, "other.txt")
	if err := os.WriteFile(sibling, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "thumbnail.png")
	img := solid(4, 4, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	if err := WritePNG(path, img); err != nil {
		t.Fatal(err)
	}
	if err := WritePNG(path, img); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(sibling)
	if err != nil || string(b) != "keep" {
		t.Fatalf("sibling %q %v", b, err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width != 4 || cfg.Height != 4 {
		t.Fatalf("png %v %v", cfg, err)
	}
}

func TestThumbnailFileUsesStitchAssets(t *testing.T) {
	root := filepath.Join(t.TempDir(), "exports")
	t.Setenv("EXPORTS_DIR", root)
	got := ThumbnailFile("abc")
	want := filepath.Join(root, "stitch-assets", "abc", "thumbnail.png")
	if got != want {
		t.Fatalf("got %s", got)
	}
	if strings.Contains(got, "other.txt") {
		t.Fatal(got)
	}
}

func solid(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func near(c color.RGBA, r, g, b uint8) bool {
	return abs8(c.R, r) < 8 && abs8(c.G, g) < 8 && abs8(c.B, b) < 8
}

func abs8(a, b uint8) int {
	d := int(a) - int(b)
	if d < 0 {
		return -d
	}
	return d
}
