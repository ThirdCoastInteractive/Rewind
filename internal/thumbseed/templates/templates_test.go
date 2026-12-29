package templates

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/poster"
	"thirdcoast.systems/rewind/internal/thumbassets"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
	"thirdcoast.systems/rewind/pkg/typefaces"
)

func TestTemplates(t *testing.T) {
	got := Templates()
	if len(got) != len(thumbtmpl.SeedKeys) || len(got) != 15 {
		t.Fatalf("count %d catalog %d", len(got), len(thumbtmpl.SeedKeys))
	}
	wantTags := map[string][]string{
		"giant_face":     {"face", "reaction"},
		"vs_split":       {"vs", "split"},
		"reaction_inset": {"reaction"},
		"tabloid":        {"tabloid"},
		"noir_accent":    {"portrait"},
		"callout":        {"callout"},
		"minimal":        {"minimal", "face"},
		"evidence_board": {"evidence"},
		"news_ticker":    {"news"},
		"meme_chaos":     {"meme", "gag"},
		"bobblehead":     {"gag"},
		"before_after":   {"split"},
		"closeup_glow":   {"face", "portrait"},
		"quote_card":     {"quote"},
		"scoreboard":     {"game"},
	}
	vocab := map[string]bool{}
	for _, tag := range thumbtmpl.TagVocabulary {
		vocab[tag] = true
	}
	for i, tpl := range got {
		if tpl.Key != thumbtmpl.SeedKeys[i] {
			t.Fatalf("key %d: got %s", i, tpl.Key)
		}
		if tpl.SpecVersion != thumbtmpl.SpecVersion || strings.TrimSpace(tpl.Name) == "" {
			t.Fatalf("%s identity", tpl.Key)
		}
		if !slices.Equal(tpl.Tags, wantTags[tpl.Key]) {
			t.Fatalf("%s tags %v", tpl.Key, tpl.Tags)
		}
		for _, tag := range tpl.Tags {
			if !vocab[tag] {
				t.Fatalf("%s tag %s is outside the vocabulary", tpl.Key, tag)
			}
		}
		if _, ok := tpl.Variants[thumbtmpl.Aspect16x9]; !ok {
			t.Fatalf("%s missing 16:9", tpl.Key)
		}
		if _, ok := tpl.Variants[thumbtmpl.Aspect9x16]; !ok {
			t.Fatalf("%s missing 9:16", tpl.Key)
		}
		if len(tpl.Variants) != 2 {
			t.Fatalf("%s variant count %d", tpl.Key, len(tpl.Variants))
		}
		subjects := 0
		seenAspect := false
		for aspect, variant := range tpl.Variants {
			n := 0
			for _, l := range variant.Layers {
				if l.Type == thumbtmpl.LayerSubject {
					n++
				}
			}
			if !seenAspect {
				subjects = n
				seenAspect = true
			} else if n != subjects {
				t.Fatalf("%s subject count differs on %s", tpl.Key, aspect)
			}
			if aspect == thumbtmpl.Aspect9x16 && landscapeSplit(variant) {
				t.Fatalf("%s 9:16 is still a landscape split", tpl.Key)
			}
			checkVariant(t, tpl.Key, aspect, variant)
		}
		wantReflow := thumbtmpl.ReflowScale
		if subjects >= 2 {
			wantReflow = thumbtmpl.ReflowStack
		}
		if tpl.Reflow != wantReflow {
			t.Fatalf("%s reflow %s, want %s", tpl.Key, tpl.Reflow, wantReflow)
		}
		raw, err := json.Marshal(tpl)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := thumbtmpl.ParseTemplate(raw)
		if err != nil {
			t.Fatalf("%s round trip: %v", tpl.Key, err)
		}
		if !reflect.DeepEqual(parsed, tpl) {
			t.Fatalf("%s round trip changed the template", tpl.Key)
		}
	}
	checkSignatures(t, got)

	ctx := context.Background()
	frames := []image.Image{
		faceFrame(720, 720, color.RGBA{R: 0x22, G: 0x66, B: 0xAA, A: 0xff}, color.RGBA{R: 0xF1, G: 0xC2, B: 0x7D, A: 0xff}, false),
		faceFrame(720, 720, color.RGBA{R: 0xCC, G: 0x44, B: 0x22, A: 0xff}, color.RGBA{R: 0xE8, G: 0xB0, B: 0x90, A: 0xff}, true),
	}
	native := []image.Point{frames[0].Bounds().Size(), frames[1].Bounds().Size()}
	fonts := make([]string, 0, len(typefaces.Installed()))
	for _, f := range typefaces.Installed() {
		if f.Family != "" {
			fonts = append(fonts, f.Family)
		}
	}
	if len(fonts) == 0 {
		t.Fatal("no installed fonts")
	}
	theme := thumbtmpl.Theme{
		Key: "preview", Name: "Preview",
		Accent: "#FFD400", Fill: "#FFFFFF", Outline: "#111111",
		Fonts: []string{"Anton"},
	}
	for _, tpl := range got {
		for _, aspect := range []string{thumbtmpl.Aspect16x9, thumbtmpl.Aspect9x16} {
			img, _, err := poster.RenderTemplate(ctx, poster.TemplateInput{
				Template:       tpl,
				Aspect:         aspect,
				Width:          640,
				Hook:           "JER'S HAT",
				Hook2:          "SCHEME",
				ShowName:       "KINO",
				Theme:          theme,
				Frames:         frames,
				Native:         native,
				Cutout:         nil,
				OpenAsset:      thumbassets.Open,
				InstalledFonts: fonts,
			})
			if err != nil {
				t.Fatalf("%s %s: %v", tpl.Key, aspect, err)
			}
			if img == nil || img.Bounds().Dx() == 0 || img.Bounds().Dy() == 0 {
				t.Fatalf("%s %s: empty image", tpl.Key, aspect)
			}
			name := tpl.Key + "_" + strings.ReplaceAll(aspect, ":", "x") + ".png"
			writePNG(t, filepath.Join("testdata", name), img)
		}
	}
}

func checkSignatures(t *testing.T, got []thumbtmpl.Template) {
	t.Helper()
	byKey := map[string]thumbtmpl.Template{}
	for _, tpl := range got {
		byKey[tpl.Key] = tpl
	}
	noir := byKey["noir_accent"].Variants[thumbtmpl.Aspect16x9]
	if !hasGrade(noir, thumbtmpl.GradeBW) || !hasGrade(byKey["noir_accent"].Variants[thumbtmpl.Aspect9x16], thumbtmpl.GradeBW) {
		t.Fatal("noir_accent subject is not graded bw")
	}
	for _, aspect := range []string{thumbtmpl.Aspect16x9, thumbtmpl.Aspect9x16} {
		g := byKey["closeup_glow"].Variants[aspect].Global.Vignette
		if math.Abs(g-0.85) > 0.001 {
			t.Fatalf("closeup_glow %s vignette %v", aspect, g)
		}
		if !hasType(byKey["bobblehead"].Variants[aspect], thumbtmpl.LayerBobblehead) {
			t.Fatalf("bobblehead %s has no bobblehead layer", aspect)
		}
		if !hasShape(byKey["vs_split"].Variants[aspect], thumbtmpl.ShapeBurst) {
			t.Fatalf("vs_split %s has no burst", aspect)
		}
		if !hasShape(byKey["callout"].Variants[aspect], thumbtmpl.ShapeCircle) || !hasShape(byKey["callout"].Variants[aspect], thumbtmpl.ShapeArrow) {
			t.Fatalf("callout %s is missing the circle or arrow", aspect)
		}
		if !hasShape(byKey["tabloid"].Variants[aspect], thumbtmpl.ShapeBanner) || !hasShape(byKey["tabloid"].Variants[aspect], thumbtmpl.ShapeBar) {
			t.Fatalf("tabloid %s is missing the banner or bar", aspect)
		}
		if !hasText(byKey["news_ticker"].Variants[aspect], "LIVE") || !hasText(byKey["news_ticker"].Variants[aspect], "{show_name}") {
			t.Fatalf("news_ticker %s is missing LIVE or the show name", aspect)
		}
		if !hasText(byKey["scoreboard"].Variants[aspect], "{show_name}") {
			t.Fatalf("scoreboard %s is missing the show name", aspect)
		}
	}
	tall := byKey["vs_split"].Variants[thumbtmpl.Aspect9x16]
	var ys []float64
	for _, l := range tall.Layers {
		if l.Type == thumbtmpl.LayerSubject {
			if math.Abs(l.X-0.5) > 0.001 {
				t.Fatalf("vs_split 9:16 subject x %v", l.X)
			}
			ys = append(ys, l.Y)
		}
	}
	if len(ys) != 2 || math.Abs(ys[0]-0.28) > 0.001 || math.Abs(ys[1]-0.72) > 0.001 {
		t.Fatalf("vs_split 9:16 stack %v", ys)
	}
}

func checkVariant(t *testing.T, key, aspect string, v thumbtmpl.Variant) {
	t.Helper()
	if len(v.Layers) == 0 {
		t.Fatalf("%s %s has no layers", key, aspect)
	}
	switch v.Background.Kind {
	case thumbtmpl.BGBlurredFrame:
		if v.Background.FrameSlot != thumbtmpl.SlotSubject1 {
			t.Fatalf("%s %s blurred slot %s", key, aspect, v.Background.FrameSlot)
		}
	case thumbtmpl.BGTexture:
		switch v.Background.Texture {
		case "paper", "red_tabloid", "newsroom", "casino":
		default:
			t.Fatalf("%s %s texture %s", key, aspect, v.Background.Texture)
		}
	case thumbtmpl.BGSolid:
		if v.Background.Color != field {
			t.Fatalf("%s %s background %s", key, aspect, v.Background.Color)
		}
	default:
		t.Fatalf("%s %s background %s", key, aspect, v.Background.Kind)
	}
	seen := map[string]bool{}
	for _, l := range v.Layers {
		if l.ID == "" || seen[l.ID] {
			t.Fatalf("%s %s duplicate layer %q", key, aspect, l.ID)
		}
		seen[l.ID] = true
		colors := []string{l.Fill, l.Fill2, l.Color, l.Color2, l.Stroke.Color, l.Shadow.Color, l.Glow.Color}
		if l.Highlight != nil {
			colors = append(colors, l.Highlight.Color)
		}
		if l.Border != nil {
			colors = append(colors, l.Border.Color)
		}
		for _, c := range colors {
			if c == "" || c == accent || c == fill || c == ink || c == tabloidRed {
				continue
			}
			t.Fatalf("%s %s layer %s color %s", key, aspect, l.ID, c)
		}
		switch l.Type {
		case thumbtmpl.LayerText:
			if l.Font != face {
				t.Fatalf("%s %s layer %s font %s", key, aspect, l.ID, l.Font)
			}
			if l.Size < 0.08 || l.Size > 0.28 {
				t.Fatalf("%s %s layer %s size %v", key, aspect, l.ID, l.Size)
			}
			if l.MaxLines != 2 {
				t.Fatalf("%s %s layer %s max lines %d", key, aspect, l.ID, l.MaxLines)
			}
			if math.Abs(l.Stroke.Width-0.008) > 0.0001 {
				t.Fatalf("%s %s layer %s stroke %v", key, aspect, l.ID, l.Stroke.Width)
			}
			if l.Shadow.Width != 0 || math.Abs(l.Shadow.DX-0.004) > 0.0001 || math.Abs(l.Shadow.DY-0.004) > 0.0001 {
				t.Fatalf("%s %s layer %s shadow %+v", key, aspect, l.ID, l.Shadow)
			}
		case thumbtmpl.LayerSubject, thumbtmpl.LayerBobblehead:
			if l.MissingCutoutMode != thumbtmpl.CutoutModeBox {
				t.Fatalf("%s %s layer %s fallback %s", key, aspect, l.ID, l.MissingCutoutMode)
			}
			if l.HeadScale != 0 && (l.HeadScale < 1.15 || l.HeadScale > 2.4) {
				t.Fatalf("%s %s layer %s head scale %v", key, aspect, l.ID, l.HeadScale)
			}
		case thumbtmpl.LayerSticker:
			if l.Asset != "star" && l.Asset != "bolt" {
				t.Fatalf("%s %s sticker %s", key, aspect, l.Asset)
			}
		}
	}
}

func landscapeSplit(v thumbtmpl.Variant) bool {
	var photos []thumbtmpl.Layer
	for _, l := range v.Layers {
		switch l.Type {
		case thumbtmpl.LayerSubject, thumbtmpl.LayerFrame, thumbtmpl.LayerBobblehead:
			photos = append(photos, l)
		}
	}
	for i := range photos {
		for j := i + 1; j < len(photos); j++ {
			if math.Abs(photos[i].Y-photos[j].Y) < 0.12 && math.Abs(photos[i].X-photos[j].X) > 0.25 {
				return true
			}
		}
	}
	return false
}

func hasGrade(v thumbtmpl.Variant, kind string) bool {
	for _, l := range v.Layers {
		if l.Type == thumbtmpl.LayerSubject && l.Grade != nil && l.Grade.Kind == kind && l.Grade.Amount == 1 {
			return true
		}
	}
	return false
}

func hasType(v thumbtmpl.Variant, kind string) bool {
	for _, l := range v.Layers {
		if l.Type == kind {
			return true
		}
	}
	return false
}

func hasShape(v thumbtmpl.Variant, kind string) bool {
	for _, l := range v.Layers {
		if l.Type == thumbtmpl.LayerShape && l.Shape == kind {
			return true
		}
	}
	return false
}

func hasText(v thumbtmpl.Variant, text string) bool {
	for _, l := range v.Layers {
		if l.Type == thumbtmpl.LayerText && l.Text == text {
			return true
		}
	}
	return false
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
