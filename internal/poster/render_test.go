package poster

import (
	"image"
	"image/color"
	"image/draw"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderMissingFont(t *testing.T) {
	dst := image.NewRGBA(image.Rect(0, 0, 32, 32))
	err := DrawWords(dst, []string{"HI"}, Style{FontFile: filepath.Join(t.TempDir(), "missing.ttf")})
	if err == nil || !strings.Contains(err.Error(), "font") {
		t.Fatalf("err=%v", err)
	}
	if !blank(dst) {
		t.Fatal("missing font drew pixels")
	}
}

func TestNamedFontLabelFallsBack(t *testing.T) {
	dst := blackImage(80, 40)
	for _, name := range []string{"Anton", "Bebas"} {
		if err := DrawWords(dst, []string{"A"}, Style{Name: name}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestTwoToneAndHighlightChangePixels(t *testing.T) {
	base := renderWords(t, Style{})
	if ink(base) == 0 {
		t.Fatal("text drew no pixels")
	}
	word := 0
	yellow := "#ffff00"
	withHi := renderWords(t, Style{Highlight: &Highlight{Word: &word, Color: &yellow}})
	if samePix(base, withHi) {
		t.Fatal("highlight did not change pixels")
	}
	split := 1
	red, blue := "#ff0000", "#0000ff"
	tone := renderWords(t, Style{TwoTone: &TwoTone{Split: &split, First: &red, Rest: &blue}})
	if samePix(base, tone) {
		t.Fatal("two-tone split did not change pixels")
	}
	if samePix(withHi, tone) {
		t.Fatal("highlight and two-tone rendered the same image")
	}
}

func TestOutlinePassesWidenStroke(t *testing.T) {
	w1, w4 := 1.0, 4.0
	red := "#ff0000"
	white := "#ffffff"
	thin := renderWords(t, Style{Outline: &Outline{Width: &w1, Color: &red}, Fill: &Fill{Top: &white}})
	thick := renderWords(t, Style{Outline: &Outline{Width: &w4, Color: &red}, Fill: &Fill{Top: &white}})
	if n, m := countRed(thin), countRed(thick); m <= n {
		t.Fatalf("stroke pixels width1=%d width4=%d", n, m)
	}
}

func TestRotationChangesPixels(t *testing.T) {
	base := renderWords(t, Style{})
	angle := 25.0
	turned := renderWords(t, Style{Rotation: &angle})
	if samePix(base, turned) {
		t.Fatal("rotation did not change pixels")
	}
}

func renderWords(t *testing.T, style Style) *image.RGBA {
	t.Helper()
	img := blackImage(240, 80)
	if err := DrawWords(img, []string{"ONE", "TWO"}, style); err != nil {
		t.Fatal(err)
	}
	return img
}

func blackImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.Black), image.Point{}, draw.Src)
	return img
}

func blank(img *image.RGBA) bool {
	for _, p := range img.Pix {
		if p != 0 {
			return false
		}
	}
	return true
}

func samePix(a, b *image.RGBA) bool {
	if a.Bounds() != b.Bounds() || len(a.Pix) != len(b.Pix) {
		return false
	}
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			return false
		}
	}
	return true
}

func ink(img *image.RGBA) int {
	n := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i]|img.Pix[i+1]|img.Pix[i+2] != 0 {
			n++
		}
	}
	return n
}

func countRed(img *image.RGBA) int {
	n := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] > 200 && img.Pix[i+1] < 40 && img.Pix[i+2] < 40 {
			n++
		}
	}
	return n
}

func TestHighlightBoxChangesPixels(t *testing.T) {
	base := renderWords(t, Style{})
	with := renderWords(t, Style{HighlightBox: &HighlightBox{Color: "#ff0000", Pad: []float64{6, 4}}})
	if samePix(base, with) || countRed(with) == 0 {
		t.Fatal("highlight_box did not change pixels")
	}
}

func TestHighlightChangesPixels(t *testing.T) {
	base := renderWords(t, Style{})
	word := 0
	yellow := "#ffff00"
	with := renderWords(t, Style{Highlight: &Highlight{Word: &word, Color: &yellow, Pad: []float64{4, 3}}})
	if samePix(base, with) {
		t.Fatal("highlight did not change pixels")
	}
}

func TestGlowChangesPixels(t *testing.T) {
	base := renderWords(t, Style{})
	width := 6.0
	cyan := "#00ffff"
	with := renderWords(t, Style{Glow: &Glow{Width: &width, Color: &cyan}})
	if samePix(base, with) || countCyan(with) == 0 {
		t.Fatal("glow did not change pixels")
	}
}

func TestShadowOffsetChangesPixels(t *testing.T) {
	base := renderWords(t, Style{})
	dx, dy := 7.0, 4.0
	zero := 0.0
	magenta := "#ff00ff"
	with := renderWords(t, Style{Shadow: &Shadow{DX: &dx, DY: &dy, Blur: &zero, Color: &magenta}})
	if samePix(base, with) || countMagenta(with) == 0 {
		t.Fatal("shadow offset was not visible")
	}
}

func TestShadowBlurOnDrawWordsUnsupported(t *testing.T) {
	blur := 4.0
	dst := blackImage(80, 40)
	err := DrawWords(dst, []string{"HI"}, Style{Shadow: &Shadow{Blur: &blur}})
	if err == nil || !strings.Contains(err.Error(), "shadow blur is unsupported") {
		t.Fatalf("blur err=%v", err)
	}
	if !samePix(dst, blackImage(80, 40)) {
		t.Fatal("unsupported blur changed pixels")
	}
}

func TestTwoToneRestDoesNotDefaultToWhite(t *testing.T) {
	split := 1
	red := "#ff0000"
	withFill2 := renderWords(t, Style{TwoTone: &TwoTone{Split: &split}, Fill2: &red})
	left, lok := edgeInk(withFill2, true)
	right, rok := edgeInk(withFill2, false)
	if !lok || !rok || left == right || countRed(withFill2) == 0 {
		t.Fatalf("fill2 rest: left=%v right=%v red=%d", left, right, countRed(withFill2))
	}
	if right.R < 200 || right.G > 40 || right.B > 40 {
		t.Fatalf("second word was not fill2 red: %+v", right)
	}
	accent := "#00ff00"
	withAccent := renderWords(t, Style{TwoTone: &TwoTone{Split: &split}, Accent: &accent})
	right, rok = edgeInk(withAccent, false)
	if !rok || right.G < 200 || right.R > 40 {
		t.Fatalf("second word was not accent: %+v", right)
	}
	fallback := renderWords(t, Style{TwoTone: &TwoTone{Split: &split}})
	right, rok = edgeInk(fallback, false)
	if !rok || right.R < 240 || right.G < 180 || right.B > 40 {
		t.Fatalf("unset rest implied white: %+v", right)
	}
	white := "#ffffff"
	explicit := renderWords(t, Style{TwoTone: &TwoTone{Split: &split, Rest: &white}, Fill2: &red})
	right, rok = edgeInk(explicit, false)
	if !rok || countRed(explicit) != 0 || right.R < 240 || right.G < 240 || right.B < 240 {
		t.Fatalf("explicit white rest: right=%v red=%d", right, countRed(explicit))
	}
}

func TestNamedFontHookFamilies(t *testing.T) {
	size := 32.0
	for _, name := range []string{"Archivo Black", "Bangers", "Luckiest Guy"} {
		dst := blackImage(180, 72)
		if err := DrawWords(dst, []string{"A"}, Style{Name: name, FontSize: &size}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if ink(dst) == 0 {
			t.Fatalf("%s drew nothing", name)
		}
	}
}

func countCyan(img *image.RGBA) int {
	n := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] < 40 && img.Pix[i+1] > 120 && img.Pix[i+2] > 120 && img.Pix[i+3] > 0 {
			n++
		}
	}
	return n
}

func countMagenta(img *image.RGBA) int {
	n := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] > 180 && img.Pix[i+1] < 40 && img.Pix[i+2] > 180 {
			n++
		}
	}
	return n
}

func edgeInk(img *image.RGBA, left bool) (color.NRGBA, bool) {
	b := img.Bounds()
	x0, x1, step := b.Min.X, b.Max.X, 1
	if !left {
		x0, x1, step = b.Max.X-1, b.Min.X-1, -1
	}
	for x := x0; x != x1; x += step {
		for y := b.Min.Y; y < b.Max.Y; y++ {
			c := img.RGBAAt(x, y)
			if c.A > 200 && (c.R|c.G|c.B) > 0 {
				return color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A}, true
			}
		}
	}
	return color.NRGBA{}, false
}
