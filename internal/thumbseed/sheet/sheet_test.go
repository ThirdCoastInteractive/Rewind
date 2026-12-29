package sheet

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/thumbassets"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

func TestSheetFixture(t *testing.T) {
	ctx := context.Background()
	templates := []thumbtmpl.Template{
		mustTemplate(t, tinyTemplate("one_face", "One face", "#111111", thumbtmpl.SlotSubject1)),
		mustTemplate(t, tinyTemplate("two_face", "Two face", "#1a1a1a", thumbtmpl.SlotSubject2)),
	}
	themes := []thumbtmpl.Theme{
		{Key: "gold", Name: "Gold", Accent: "#FFD400", Fill: "#FFFFFF", Outline: "#111111", Fonts: []string{"Anton"}},
		{Key: "red", Name: "Red", Accent: "#E10600", Fill: "#FFFFFF", Outline: "#111111", Fonts: []string{"Anton"}},
	}
	frames := []image.Image{
		solidFrame(480, 480, color.RGBA{R: 0x33, G: 0x88, B: 0xcc, A: 0xff}),
		solidFrame(480, 480, color.RGBA{R: 0xcc, G: 0x44, B: 0x22, A: 0xff}),
	}
	fonts := installedFamilies(t)

	img, err := Sheet(ctx, templates, themes, frames, thumbassets.Open, fonts)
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
	writePNG(t, filepath.Join("testdata", "fixture_sheet.png"), img)

	if _, err := Sheet(ctx, nil, themes, frames, thumbassets.Open, fonts); err == nil {
		t.Fatal("nil templates was accepted")
	}
	if _, err := Sheet(ctx, []thumbtmpl.Template{}, themes, frames, thumbassets.Open, fonts); err == nil {
		t.Fatal("empty templates was accepted")
	}
	if _, err := Sheet(ctx, templates, nil, frames, thumbassets.Open, fonts); err == nil {
		t.Fatal("empty themes was accepted")
	}

	bad := templates[0]
	bad.Key = "bad_font"
	for aspect, variant := range bad.Variants {
		layers := append([]thumbtmpl.Layer(nil), variant.Layers...)
		layers[1].Font = "Definitely Missing Thumbnail Typeface"
		variant.Layers = layers
		bad.Variants[aspect] = variant
	}
	_, err = Sheet(ctx, []thumbtmpl.Template{bad}, themes[:1], frames, thumbassets.Open, fonts)
	if err == nil || !strings.Contains(err.Error(), "bad_font") || !strings.Contains(err.Error(), "gold") || !strings.Contains(err.Error(), thumbtmpl.Aspect16x9) {
		t.Fatalf("cell error: %v", err)
	}
}

func TestLowContrastHook(t *testing.T) {
	tpl := mustTemplate(t, thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         "low_contrast",
		Name:        "Low contrast",
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: {
				Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#FFFFFF"},
				Layers: []thumbtmpl.Layer{{
					Type:   thumbtmpl.LayerText,
					Slot:   thumbtmpl.SlotHook,
					Text:   "{hook}",
					Font:   "Anton",
					Fill:   "#F5F5F5",
					Size:   0.12,
					Anchor: thumbtmpl.AnchorCenter,
					X:      0.5,
					Y:      0.42,
					W:      0.9,
					H:      0.4,
					Stroke: thumbtmpl.Stroke{Width: 0},
					Shadow: thumbtmpl.FX{Width: 0},
				}},
			},
		},
	})
	_, rep, err := poster.RenderTemplate(context.Background(), poster.TemplateInput{
		Template:       tpl,
		Aspect:         thumbtmpl.Aspect16x9,
		Width:          canvasWidth,
		Hook:           "JER'S HAT",
		Theme:          thumbtmpl.Theme{Key: "plain", Name: "Plain", Accent: "#FFD400", Fill: "#FFFFFF", Outline: "#111111", Fonts: []string{"Anton"}},
		InstalledFonts: installedFamilies(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range rep.Warnings {
		if w.Code == "low_contrast" {
			return
		}
	}
	t.Fatalf("warnings missing low_contrast: %+v", rep.Warnings)
}

func tinyTemplate(key, name, bg, slot string) thumbtmpl.Template {
	subject := thumbtmpl.Layer{
		Type:   thumbtmpl.LayerSubject,
		Slot:   slot,
		Anchor: thumbtmpl.AnchorCenter,
		X:      0.5,
		Y:      0.42,
		W:      0.72,
		H:      0.62,
	}
	text := thumbtmpl.Layer{
		Type:   thumbtmpl.LayerText,
		Slot:   thumbtmpl.SlotHook,
		Text:   "{hook}",
		Font:   "{font}",
		Fill:   "{accent}",
		Anchor: thumbtmpl.AnchorBottom,
		X:      0.5,
		Y:      0.94,
		W:      0.9,
		H:      0.24,
		Size:   0.12,
		Stroke: thumbtmpl.Stroke{Color: "{outline}", Width: 0},
		Shadow: thumbtmpl.FX{Width: 0},
	}
	variant := thumbtmpl.Variant{
		Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: bg},
		Layers:     []thumbtmpl.Layer{subject, text},
	}
	return thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         key,
		Name:        name,
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: variant,
			thumbtmpl.Aspect9x16: variant,
		},
	}
}

func mustTemplate(t *testing.T, tpl thumbtmpl.Template) thumbtmpl.Template {
	t.Helper()
	raw, err := json.Marshal(tpl)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := thumbtmpl.ParseTemplate(raw)
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, raw)
	}
	return parsed
}

func installedFamilies(t *testing.T) []string {
	t.Helper()
	faces := typefaces.Installed()
	fonts := make([]string, 0, len(faces))
	for _, face := range faces {
		if face.Family != "" {
			fonts = append(fonts, face.Family)
		}
	}
	if len(fonts) == 0 {
		t.Fatal("no installed fonts")
	}
	return fonts
}

func solidFrame(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	return img
}

func writePNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
