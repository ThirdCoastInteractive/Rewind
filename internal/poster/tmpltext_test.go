package poster

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

func TestHookFontDoesNotSilentlyFallBack(t *testing.T) {
	_, err := DrawHook("HI", HookStyle{}, 64, 32)
	if err == nil || !strings.Contains(err.Error(), "font is required") {
		t.Fatalf("empty font: %v", err)
	}
	for _, name := range []string{"Impact", "Komika", "Definitely Missing Thumbnail Typeface"} {
		img, err := DrawHook("HI", HookStyle{Font: name, SizePx: 32, Fill: color.White}, 120, 48)
		if err == nil || !strings.Contains(err.Error(), "unavailable") {
			t.Fatalf("%s: %v", name, err)
		}
		if img != nil && !blank(img) {
			t.Fatalf("%s drew a fallback", name)
		}
	}
}

func TestHookFamiliesDraw(t *testing.T) {
	for _, name := range []string{"Archivo Black", "Bangers", "Luckiest Guy", "Montserrat ExtraBold"} {
		img, err := DrawHook("GO", HookStyle{Font: name, SizePx: 48, Fill: color.White, Align: "left"}, 240, 100)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if img.Bounds().Dx() > 240 || img.Bounds().Dy() > 100 || blank(img) {
			t.Fatalf("%s bounds %v", name, img.Bounds())
		}
	}
}

func TestHookBangersDrawsStroke(t *testing.T) {
	img := mustHook(t, "JER'S HAT", HookStyle{
		Font: "Bangers", SizePx: 120, Fill: color.White, Align: "center",
		StrokeColor: color.NRGBA{R: 16, G: 16, B: 16, A: 255}, StrokePx: 6,
	}, 860, 240)
	if countExact(img, color.NRGBA{R: 255, G: 255, B: 255, A: 255}) < 20 || countDark(img) < 20 {
		t.Fatal("bangers hook missing white fill or dark stroke")
	}
}

func TestHookEffectsChangePixels(t *testing.T) {
	baseStyle := HookStyle{Font: "Bangers", SizePx: 72, Fill: color.White, Align: "center"}
	base := mustHook(t, "HAT", baseStyle, 460, 200)
	strokeStyle := baseStyle
	strokeStyle.StrokePx = 5
	strokeStyle.StrokeColor = color.NRGBA{A: 255}
	stroke := mustHook(t, "HAT", strokeStyle, 460, 200)
	if samePix(base, stroke) || countDark(stroke) == 0 {
		t.Fatal("stroke did not change pixels")
	}
	shadowStyle := baseStyle
	shadowStyle.ShadowDX = 8
	shadowStyle.ShadowDY = 5
	shadowStyle.ShadowColor = color.NRGBA{R: 255, G: 0, B: 255, A: 255}
	shadow := mustHook(t, "HAT", shadowStyle, 460, 200)
	if samePix(base, shadow) || countMagenta(shadow) == 0 {
		t.Fatal("shadow did not change pixels")
	}
	glowStyle := baseStyle
	glowStyle.GlowPx = 7
	glowStyle.GlowColor = color.NRGBA{R: 0, G: 255, B: 255, A: 255}
	glow := mustHook(t, "HAT", glowStyle, 460, 200)
	if samePix(base, glow) || countCyan(glow) == 0 {
		t.Fatal("glow did not change pixels")
	}
	hiStyle := baseStyle
	hiStyle.Highlight = color.NRGBA{R: 255, G: 220, B: 0, A: 255}
	hiStyle.HighlightPadPx = 8
	hi := mustHook(t, "HAT", hiStyle, 460, 200)
	if samePix(base, hi) || countExact(hi, color.NRGBA{R: 255, G: 220, B: 0, A: 255}) == 0 {
		t.Fatal("highlight did not change pixels")
	}
}

func TestHookEmphasisColorAndScale(t *testing.T) {
	red := color.NRGBA{R: 230, G: 20, B: 40, A: 255}
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	idx := 1
	img := mustHook(t, "AAAA BBBB", HookStyle{
		Font: "Bangers", SizePx: 64, Fill: white, Align: "left",
		EmphasisIndex: &idx, EmphasisColor: red, EmphasisScale: 1,
	}, 720, 160)
	if countExact(img, red) < 15 || countExact(img, white) < 15 {
		t.Fatal("emphasis or fill missing")
	}
	if minXOf(img, red) <= minXOf(img, white) {
		t.Fatal("index emphasis was not the second word")
	}
	byWord := mustHook(t, "AAAA BBBB", HookStyle{
		Font: "Bangers", SizePx: 64, Fill: white, Align: "left",
		EmphasisWord: "bbbb", EmphasisColor: red,
	}, 720, 160)
	if minXOf(byWord, red) <= minXOf(byWord, white) {
		t.Fatal("word emphasis missed the second word")
	}
	first := 0
	indexWins := mustHook(t, "AAAA BBBB", HookStyle{
		Font: "Bangers", SizePx: 64, Fill: white, Align: "left",
		EmphasisIndex: &first, EmphasisWord: "BBBB", EmphasisColor: red,
	}, 720, 160)
	if minXOf(indexWins, red) >= minXOf(indexWins, white) {
		t.Fatal("emphasis index did not beat the word match")
	}
	normal := mustHook(t, "AAAA BBBB", HookStyle{
		Font: "Bangers", SizePx: 48, Fill: white, Align: "left",
		EmphasisIndex: &first, EmphasisScale: 1, EmphasisColor: red,
	}, 800, 220)
	big := mustHook(t, "AAAA BBBB", HookStyle{
		Font: "Bangers", SizePx: 48, Fill: white, Align: "left",
		EmphasisIndex: &first, EmphasisScale: 2, EmphasisColor: red,
	}, 800, 220)
	if inkHeight(big) <= inkHeight(normal) {
		t.Fatalf("emphasis scale did not grow: %d vs %d", inkHeight(big), inkHeight(normal))
	}
}

func TestHookAlignAndDefaultSize(t *testing.T) {
	style := HookStyle{Font: "Luckiest Guy", SizePx: 52, Fill: color.White}
	left := style
	left.Align = "left"
	center := style
	center.Align = "center"
	right := style
	right.Align = "right"
	l := mustHook(t, "GO", left, 520, 140)
	c := mustHook(t, "GO", center, 520, 140)
	r := mustHook(t, "GO", right, 520, 140)
	if inkMinX(l) >= inkMinX(c) || inkMinX(c) >= inkMinX(r) {
		t.Fatalf("align min x left=%d center=%d right=%d", inkMinX(l), inkMinX(c), inkMinX(r))
	}
	size := thumbtmpl.HookDefaultSizeFrac * 100
	def := mustHook(t, "A", HookStyle{Font: "Anton", Fill: color.White, Align: "left"}, 300, 100)
	explicit := mustHook(t, "A", HookStyle{Font: "Anton", SizePx: size, Fill: color.White, Align: "left"}, 300, 100)
	if !samePix(def, explicit) {
		t.Fatal("SizePx 0 did not start at 0.16 of the box height")
	}
}

func TestHookShrinksToFloorWithoutError(t *testing.T) {
	img, err := DrawHook("SUPERCALIFRAGILISTIC", HookStyle{
		Font: "Anton", SizePx: 160, Fill: color.White, Align: "center",
	}, 80, 220)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() > 80 || img.Bounds().Dy() > 220 || blank(img) {
		t.Fatalf("overflow or blank %v", img.Bounds())
	}
	if h := inkHeight(img); h < 24 {
		t.Fatalf("shrank below the size floor, ink height %d", h)
	}
	wrapped, err := DrawHook("ONE TWO THREE FOUR", HookStyle{
		Font: "Archivo Black", SizePx: 70, Fill: color.White, MaxLines: 2, Align: "center",
	}, 180, 220)
	if err != nil || blank(wrapped) || wrapped.Bounds().Dx() > 180 || wrapped.Bounds().Dy() > 220 {
		t.Fatalf("wrap: %v bounds %v", err, wrapped.Bounds())
	}
}

func TestLegibilityContrastAndTimestamp(t *testing.T) {
	const aspect = "16:9"
	lowHook := thumbtmpl.Rect{X: 0.10, Y: 0.12, W: 0.46, H: 0.34}
	low := image.NewRGBA(image.Rect(0, 0, 960, 540))
	fillRect(low, low.Bounds(), color.NRGBA{R: 0x88, G: 0x88, B: 0x88, A: 255})
	bar := fracRect(low.Bounds(), lowHook)
	bar.Min.X += bar.Dx() / 8
	bar.Max.X -= bar.Dx() / 8
	bar.Min.Y += bar.Dy() / 5
	bar.Max.Y = bar.Min.Y + bar.Dy()/2
	fillRect(low, bar, color.NRGBA{R: 0x77, G: 0x77, B: 0x77, A: 255})
	warns := Legibility(low, aspect, lowHook)
	if !hasWarn(warns, thumbtmpl.WarnLowContrast) || hasWarn(warns, thumbtmpl.WarnTimestamp) {
		t.Fatalf("gray hook warnings: %+v", warns)
	}

	top := thumbtmpl.Rect{X: 0.04, Y: 0.05, W: 0.30, H: 0.24}
	topImg := blackImage(960, 540)
	fillRect(topImg, insetFrac(topImg.Bounds(), top), color.White)
	if warns = Legibility(topImg, aspect, top); len(warns) != 0 {
		t.Fatalf("top-left white on black: %+v", warns)
	}

	corner := thumbtmpl.Rect{X: 0.76, Y: 0.78, W: 0.22, H: 0.20}
	br := blackImage(960, 540)
	fillRect(br, insetFrac(br.Bounds(), corner), color.White)
	warns = Legibility(br, aspect, corner)
	if !hasWarn(warns, thumbtmpl.WarnTimestamp) || hasWarn(warns, thumbtmpl.WarnLowContrast) {
		t.Fatalf("bottom-right white on black: %+v", warns)
	}
}

func TestHookFixturePNGs(t *testing.T) {
	if os.Getenv("WRITE_HOOK_FIXTURES") == "1" {
		writeHookFixtures(t)
	}
	bangers := readPNG(t, filepath.Join("testdata", "tmpl", "hook-bangers.png"))
	if blank(bangers) || countExact(bangers, color.NRGBA{R: 255, G: 255, B: 255, A: 255}) < 20 || countDark(bangers) < 20 {
		t.Fatal("hook-bangers.png is blank or missing the white stroke treatment")
	}
	emphasis := readPNG(t, filepath.Join("testdata", "tmpl", "hook-emphasis.png"))
	if blank(emphasis) || countNearRed(emphasis) < 20 {
		t.Fatal("hook-emphasis.png is blank or missing the emphasis color")
	}
}

func writeHookFixtures(t *testing.T) {
	t.Helper()
	dir := filepath.Join("testdata", "tmpl")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bangers, err := DrawHook("JER'S HAT", HookStyle{
		Font: "Bangers", SizePx: 150, Fill: color.White, Align: "center",
		StrokeColor: color.NRGBA{R: 16, G: 16, B: 16, A: 255}, StrokePx: 8,
	}, 980, 320)
	if err != nil {
		t.Fatal(err)
	}
	writePNG(t, filepath.Join(dir, "hook-bangers.png"), bangers)
	idx := 1
	emphasis, err := DrawHook("JER'S HAT", HookStyle{
		Font: "Bangers", SizePx: 140, Fill: color.White, Align: "center",
		EmphasisIndex: &idx, EmphasisColor: color.NRGBA{R: 230, G: 32, B: 48, A: 255}, EmphasisScale: 1.15,
		StrokeColor: color.NRGBA{R: 12, G: 12, B: 12, A: 255}, StrokePx: 6,
	}, 980, 340)
	if err != nil {
		t.Fatal(err)
	}
	writePNG(t, filepath.Join(dir, "hook-emphasis.png"), emphasis)
}

func writePNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func readPNG(t *testing.T, path string) *image.RGBA {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	out := image.NewRGBA(img.Bounds())
	draw.Draw(out, out.Bounds(), img, img.Bounds().Min, draw.Src)
	return out
}

func mustHook(t *testing.T, text string, style HookStyle, maxW, maxH int) *image.RGBA {
	t.Helper()
	img, err := DrawHook(text, style, maxW, maxH)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() > maxW || img.Bounds().Dy() > maxH {
		t.Fatalf("image %v larger than %dx%d", img.Bounds(), maxW, maxH)
	}
	return img
}

func countExact(img *image.RGBA, c color.NRGBA) int {
	n := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] == c.R && img.Pix[i+1] == c.G && img.Pix[i+2] == c.B && img.Pix[i+3] == c.A {
			n++
		}
	}
	return n
}

func countNearRed(img *image.RGBA) int {
	n := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] > 180 && img.Pix[i+1] < 90 && img.Pix[i+2] < 100 && img.Pix[i+3] > 180 {
			n++
		}
	}
	return n
}

func countDark(img *image.RGBA) int {
	n := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i+3] > 200 && img.Pix[i] < 40 && img.Pix[i+1] < 40 && img.Pix[i+2] < 40 {
			n++
		}
	}
	return n
}

func minXOf(img *image.RGBA, c color.NRGBA) int {
	b := img.Bounds()
	for x := b.Min.X; x < b.Max.X; x++ {
		for y := b.Min.Y; y < b.Max.Y; y++ {
			p := img.RGBAAt(x, y)
			if p.R == c.R && p.G == c.G && p.B == c.B && p.A == c.A {
				return x
			}
		}
	}
	return b.Max.X
}

func inkMinX(img *image.RGBA) int {
	b := img.Bounds()
	for x := b.Min.X; x < b.Max.X; x++ {
		for y := b.Min.Y; y < b.Max.Y; y++ {
			if img.RGBAAt(x, y).A > 0 {
				return x
			}
		}
	}
	return b.Max.X
}

func inkHeight(img *image.RGBA) int {
	b := img.Bounds()
	minY, maxY := b.Max.Y, b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.RGBAAt(x, y).A > 0 {
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxY < minY {
		return 0
	}
	return maxY - minY + 1
}

func fillRect(img *image.RGBA, r image.Rectangle, c color.Color) {
	draw.Draw(img, r.Intersect(img.Bounds()), image.NewUniform(c), image.Point{}, draw.Src)
}

func fracRect(b image.Rectangle, h thumbtmpl.Rect) image.Rectangle {
	x0 := b.Min.X + int(h.X*float64(b.Dx()))
	y0 := b.Min.Y + int(h.Y*float64(b.Dy()))
	x1 := b.Min.X + int((h.X+h.W)*float64(b.Dx()))
	y1 := b.Min.Y + int((h.Y+h.H)*float64(b.Dy()))
	return image.Rect(x0, y0, x1, y1)
}

func insetFrac(b image.Rectangle, h thumbtmpl.Rect) image.Rectangle {
	r := fracRect(b, h)
	dx, dy := r.Dx()/6, r.Dy()/5
	if dx < 1 {
		dx = 1
	}
	if dy < 1 {
		dy = 1
	}
	return image.Rect(r.Min.X+dx, r.Min.Y+dy, r.Max.X-dx, r.Max.Y-dy)
}
