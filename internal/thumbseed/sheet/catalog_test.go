package sheet

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"path/filepath"
	"testing"

	"thirdcoast.systems/rewind/internal/thumbassets"
	"thirdcoast.systems/rewind/internal/thumbseed/templates"
	"thirdcoast.systems/rewind/internal/thumbseed/themes"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

func TestCatalogSheet(t *testing.T) {
	ctx := context.Background()
	templates := templates.Templates()
	if len(templates) != 15 {
		t.Fatalf("templates %d, want 15", len(templates))
	}
	themes := catalogThemes(t)
	frames := []image.Image{
		faceFrame(720, 720, color.RGBA{R: 0x22, G: 0x66, B: 0xAA, A: 0xff}, color.RGBA{R: 0xF1, G: 0xC2, B: 0x7D, A: 0xff}, false),
		faceFrame(720, 720, color.RGBA{R: 0xCC, G: 0x44, B: 0x22, A: 0xff}, color.RGBA{R: 0xE8, G: 0xB0, B: 0x90, A: 0xff}, true),
	}
	img, err := Sheet(ctx, templates, themes, frames, thumbassets.Open, installedFamilies(t))
	if err != nil {
		t.Fatal(err)
	}
	if img == nil || img.Bounds().Dx() == 0 || img.Bounds().Dy() == 0 {
		t.Fatalf("empty sheet: %v", img)
	}
	lw, lh, err := thumbtmpl.Canvas(thumbtmpl.Aspect16x9, canvasWidth)
	if err != nil {
		t.Fatal(err)
	}
	pw, ph, err := thumbtmpl.Canvas(thumbtmpl.Aspect9x16, canvasWidth)
	if err != nil {
		t.Fatal(err)
	}
	wantW := sheetMargin*2 + len(themes)*(lw+pw) + (len(themes)*2-1)*cellGap
	rowH := lh
	if ph > rowH {
		rowH = ph
	}
	wantH := sheetMargin*2 + len(templates)*rowH + (len(templates)-1)*cellGap
	if img.Bounds().Dx() != wantW || img.Bounds().Dy() != wantH {
		t.Fatalf("sheet %dx%d, want %dx%d", img.Bounds().Dx(), img.Bounds().Dy(), wantW, wantH)
	}
	writePNG(t, filepath.Join("testdata", "catalog_sheet.png"), img)
}

func catalogThemes(t *testing.T) []thumbtmpl.Theme {
	t.Helper()
	want := []string{"kino", "hate_watch", "ben_avery"}
	byKey := make(map[string]thumbtmpl.Theme, len(themes.Themes()))
	for _, theme := range themes.Themes() {
		byKey[theme.Key] = theme
	}
	out := make([]thumbtmpl.Theme, 0, len(want))
	for _, key := range want {
		theme, ok := byKey[key]
		if !ok {
			t.Fatalf("missing theme %s", key)
		}
		out = append(out, theme)
	}
	if len(out) != 3 {
		t.Fatalf("themes %d, want 3", len(out))
	}
	return out
}

func faceFrame(w, h int, bg, skin color.RGBA, hat bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	cx, cy := w/2, h/2
	rad := h / 5
	if hat {
		fillRect(img, cx-rad, cy-rad-rad/2, cx+rad, cy-rad/3, color.RGBA{R: 0xFF, G: 0xD4, B: 0x00, A: 0xff})
	}
	fillCircle(img, cx, cy, rad, skin)
	ink := color.RGBA{R: 0x11, G: 0x11, B: 0x11, A: 0xff}
	fillCircle(img, cx-rad/3, cy-rad/6, rad/8, ink)
	fillCircle(img, cx+rad/3, cy-rad/6, rad/8, ink)
	fillRect(img, cx-rad/3, cy+rad/4, cx+rad/3, cy+rad/4+rad/10, ink)
	return img
}

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	if x1 < x0 {
		x0, x1 = x1, x0
	}
	if y1 < y0 {
		y0, y1 = y1, y0
	}
	draw.Draw(img, image.Rect(x0, y0, x1, y1).Intersect(img.Bounds()), image.NewUniform(c), image.Point{}, draw.Src)
}

func fillCircle(img *image.RGBA, cx, cy, r int, c color.RGBA) {
	for y := cy - r; y <= cy+r; y++ {
		for x := cx - r; x <= cx+r; x++ {
			dx, dy := x-cx, y-cy
			if dx*dx+dy*dy <= r*r {
				if image.Pt(x, y).In(img.Bounds()) {
					img.SetRGBA(x, y, c)
				}
			}
		}
	}
}
