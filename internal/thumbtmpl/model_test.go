package thumbtmpl

import (
	"math"
	"strings"
	"testing"
)

func TestCanvasDefaults(t *testing.T) {
	w, h, err := Canvas(Aspect16x9, 0)
	if err != nil || w != 1920 || h != 1080 {
		t.Fatalf("landscape: %d %d %v", w, h, err)
	}
	w, h, err = Canvas(Aspect9x16, 0)
	if err != nil || w != 1080 || h != 1920 {
		t.Fatalf("portrait: %d %d %v", w, h, err)
	}
	fw, fh, bytes, err := YouTubeFloor(Aspect16x9)
	if err != nil || fw != 1280 || fh != 720 || bytes != MaxUploadBytes {
		t.Fatalf("youtube floor: %d %d %d %v", fw, fh, bytes, err)
	}
}

func TestPixelValuesAreNotReinterpretedAsFractions(t *testing.T) {
	authored := AuthoredCanvas{W: 1280, H: 720}
	x, y, w, h, err := FractionBox([4]float64{0.5, 0.85, 100, 40}, authored)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(x-0.5/1280) > 1e-12 {
		t.Fatalf("0.5px became a fraction of the canvas: %v", x)
	}
	px, py, pw, ph := PixelBox(x, y, w, h, authored.W, authored.H)
	if math.Abs(px-0.5) > 1e-9 || math.Abs(py-0.85) > 1e-9 || math.Abs(pw-100) > 1e-9 || math.Abs(ph-40) > 1e-9 {
		t.Fatalf("round trip changed pixels: %v %v %v %v", px, py, pw, ph)
	}
	px, _, _, _ = PixelBox(x, y, w, h, 1920, 1080)
	if math.Abs(px-0.75) > 1e-9 {
		t.Fatalf("1920 canvas should scale 0.5px by 1.5, got %v", px)
	}
	size, err := LengthFrac(72, 720)
	if err != nil || math.Abs(size-0.1) > 1e-12 {
		t.Fatalf("72px on 720 is 0.1 of height, got %v %v", size, err)
	}
}

func TestAnchorCenter(t *testing.T) {
	r := RectFromAnchor(AnchorCenter, 0.5, 0.5, 0.5, 0.5, 1920, 1080)
	if math.Abs(r.X-480) > 0.1 || math.Abs(r.Y-270) > 0.1 || math.Abs(r.W-960) > 0.1 {
		t.Fatalf("center rect: %+v", r)
	}
	fill := RectFromAnchor(AnchorFill, 0.2, 0.2, 0.1, 0.1, 100, 50)
	if fill.X != 0 || fill.Y != 0 || fill.W != 100 || fill.H != 50 {
		t.Fatalf("fill rect: %+v", fill)
	}
}

func TestParseTemplateRejectsUnknownFieldsAndBadTypes(t *testing.T) {
	if _, err := ParseTemplate([]byte(validTemplateJSON())); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseTemplate([]byte(strings.Replace(validTemplateJSON(), `"key"`, `"nope"`, 1))); err == nil {
		t.Fatal("unknown field was accepted")
	}
	bad := strings.Replace(validTemplateJSON(), `"text"`, `"nope"`, 1)
	if _, err := ParseTemplate([]byte(bad)); err == nil {
		t.Fatal("unknown layer type was accepted")
	}
}

func TestStackReflowMovesSideBySideSubjects(t *testing.T) {
	tpl, err := ParseTemplate([]byte(validTemplateJSON()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := tpl.VariantFor(Aspect9x16)
	if err != nil {
		t.Fatal(err)
	}
	var ys []float64
	for _, l := range got.Layers {
		if l.Type == LayerSubject {
			ys = append(ys, l.Y)
		}
	}
	if len(ys) != 2 || math.Abs(ys[0]-0.28) > 0.001 || math.Abs(ys[1]-0.72) > 0.001 {
		t.Fatalf("stack ys: %v", ys)
	}
	tpl.Reflow = ReflowReject
	if _, err := tpl.VariantFor(Aspect9x16); err == nil {
		t.Fatal("reject reflow returned a variant")
	}
}

func TestContrastAndTimestampCorner(t *testing.T) {
	ratio := ContrastRatio(RelLuminance(0, 0, 0), RelLuminance(255, 255, 255))
	if ratio < 20 {
		t.Fatalf("black on white contrast: %v", ratio)
	}
	if ratio >= MinLegibilityContrast && ContrastRatio(RelLuminance(120, 120, 120), RelLuminance(140, 140, 140)) >= MinLegibilityContrast {
		t.Fatal("low contrast pair was treated as legible")
	}
	hook := Rect{X: 0.84, Y: 0.88, W: 0.12, H: 0.08}
	if !Overlaps(hook, TimestampCorner(Aspect16x9)) {
		t.Fatal("hook in the duration corner did not overlap")
	}
	safe := Rect{X: 0.08, Y: 0.1, W: 0.4, H: 0.3}
	if Overlaps(safe, TimestampCorner(Aspect16x9)) {
		t.Fatal("safe hook overlapped the duration corner")
	}
	if !Upscaled(1280, 720, 1920, 1080) {
		t.Fatal("upscale was missed")
	}
	if Upscaled(1920, 1080, 1280, 720) {
		t.Fatal("downscale was flagged")
	}
}

func TestFontAndThemeTokens(t *testing.T) {
	theme := Theme{Key: "comedy", Name: "Comedy", Accent: "#ff0000", Fill: "#ffffff", Outline: "#000000", Fonts: []string{"Anton"}}
	if err := theme.Validate(); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveColor("{accent}", theme)
	if err != nil || got != "#ff0000" {
		t.Fatalf("accent: %s %v", got, err)
	}
	font, err := ResolveFont("{font}", theme)
	if err != nil || font != "Anton" {
		t.Fatalf("font: %s %v", font, err)
	}
	if err := FontAllowed("Nope", BundledFonts); err == nil {
		t.Fatal("unknown font was allowed")
	}
	if err := FontAllowed("anton", BundledFonts); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveFont("", Theme{}); err == nil {
		t.Fatal("missing font was allowed")
	}
}

func TestScratchFixtureCoversThreeShows(t *testing.T) {
	set, err := LoadScratch()
	if err != nil {
		t.Fatal(err)
	}
	one, two := 0, 0
	for _, p := range set.Projects {
		switch p.People {
		case 1:
			one++
		case 2:
			two++
		}
	}
	if one < 3 || two < 3 {
		t.Fatalf("people counts one=%d two=%d", one, two)
	}
	img := SyntheticFrame(SynthTwo, 320, 180)
	if img.Bounds().Dx() != 320 {
		t.Fatalf("synthetic size: %v", img.Bounds())
	}
}

func validTemplateJSON() string {
	return `{
	  "spec_version": 1,
	  "key": "vs_split",
	  "name": "VS split",
	  "tags": ["vs"],
	  "reflow": "stack",
	  "variants": {
	    "16:9": {
	      "background": {"kind": "solid", "color": "#111111"},
	      "layers": [
	        {"type": "subject", "slot": "subject_1", "anchor": "center", "x": 0.25, "y": 0.5, "w": 0.4, "h": 0.8},
	        {"type": "subject", "slot": "subject_2", "anchor": "center", "x": 0.75, "y": 0.5, "w": 0.4, "h": 0.8},
	        {"type": "text", "slot": "hook", "text": "{hook}", "font": "{font}", "fill": "{fill}", "anchor": "bottom", "x": 0.5, "y": 0.92, "w": 0.8, "h": 0.2, "size": 0.12}
	      ]
	    }
	  }
	}`
}
