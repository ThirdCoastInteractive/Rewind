package poster

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

func TestTemplateStackReflowRendersBothAspects(t *testing.T) {
	tpl := pairStackTemplate()
	face := thumbtmpl.SyntheticFrame(thumbtmpl.SynthOne, 640, 360)
	other := solid(640, 360, color.RGBA{R: 0x00, G: 0xcc, B: 0x44, A: 0xff})
	in := TemplateInput{
		Template: tpl,
		Frames:   []image.Image{face, other},
	}
	landIn := in
	landIn.Aspect = thumbtmpl.Aspect16x9
	land, landRep, err := RenderTemplate(context.Background(), landIn)
	if err != nil {
		t.Fatal(err)
	}
	portIn := in
	portIn.Aspect = thumbtmpl.Aspect9x16
	port, portRep, err := RenderTemplate(context.Background(), portIn)
	if err != nil {
		t.Fatal(err)
	}
	landPNG := writeTmplPNG(t, "stack_16x9.png", land)
	portPNG := writeTmplPNG(t, "stack_9x16.png", port)

	if landPNG.Bounds().Dx() != 1920 || landPNG.Bounds().Dy() != 1080 {
		t.Fatalf("16:9 canvas %v", landPNG.Bounds())
	}
	if portPNG.Bounds().Dx() != 1080 || portPNG.Bounds().Dy() != 1920 {
		t.Fatalf("9:16 canvas %v", portPNG.Bounds())
	}
	assertPairLayout(t, tpl, thumbtmpl.Aspect16x9, landPNG, true)
	assertPairLayout(t, tpl, thumbtmpl.Aspect9x16, portPNG, false)
	for _, rep := range []thumbtmpl.RenderReport{landRep, portRep} {
		if rep.TemplateKey != "pair_stack" || rep.PNGURL != "" || rep.UploadURL != "" {
			t.Fatalf("report %+v", rep)
		}
		if len(rep.Frames) != 2 || rep.Frames[0].Slot != thumbtmpl.SlotSubject1 || rep.Frames[1].Slot != thumbtmpl.SlotSubject2 {
			t.Fatalf("frames %+v", rep.Frames)
		}
		if len(rep.Warnings) != 0 {
			t.Fatalf("unexpected warnings %+v", rep.Warnings)
		}
	}
	if landRep.Aspect != thumbtmpl.Aspect16x9 || landRep.Width != 1920 || landRep.Height != 1080 {
		t.Fatalf("landscape report %+v", landRep)
	}
	if portRep.Aspect != thumbtmpl.Aspect9x16 || portRep.Width != 1080 || portRep.Height != 1920 {
		t.Fatalf("portrait report %+v", portRep)
	}
}

func TestTemplateCenteredLayer(t *testing.T) {
	tpl := thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         "centered",
		Name:        "Centered",
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: {
				Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#000000"},
				Layers: []thumbtmpl.Layer{{
					Type: thumbtmpl.LayerShape, Shape: thumbtmpl.ShapeBar, Color: "#ff00aa",
					Anchor: thumbtmpl.AnchorCenter, X: 0.5, Y: 0.5, W: 0.2, H: 0.2,
				}},
			},
		},
	}
	img, _, err := RenderTemplate(context.Background(), TemplateInput{Template: tpl, Aspect: thumbtmpl.Aspect16x9, Width: 640})
	if err != nil {
		t.Fatal(err)
	}
	got := writeTmplPNG(t, "center_layer.png", img)
	mid := got.RGBAAt(got.Bounds().Dx()/2, got.Bounds().Dy()/2)
	if !near(mid, 0xff, 0x00, 0xaa) {
		t.Fatalf("middle pixel %+v, layer is not centered", mid)
	}
	inside := got.RGBAAt(260, 180)
	if !near(inside, 0xff, 0x00, 0xaa) {
		t.Fatalf("point inside the centered rect is %+v", inside)
	}
	outside := got.RGBAAt(200, 180)
	if !near(outside, 0, 0, 0) {
		t.Fatalf("point outside the centered rect is %+v", outside)
	}
}

func TestTemplateMissingFont(t *testing.T) {
	tpl := thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         "missing_font",
		Name:        "Missing font",
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: {
				Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#000000"},
				Layers: []thumbtmpl.Layer{{
					Type: thumbtmpl.LayerText, Text: "Hello", Font: "Definitely Missing",
					Fill: "#ffffff", Anchor: thumbtmpl.AnchorCenter, X: 0.5, Y: 0.5, W: 0.6, H: 0.2, Size: 0.12,
				}},
			},
		},
	}
	_, _, err := RenderTemplate(context.Background(), TemplateInput{
		Template:       tpl,
		Aspect:         thumbtmpl.Aspect16x9,
		InstalledFonts: thumbtmpl.BundledFonts,
	})
	if err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("got %v", err)
	}
}

func TestTemplateSubjectMaskFallbackDrawsFrame(t *testing.T) {
	tpl := thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         "cutout_box",
		Name:        "Cutout box",
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: {
				Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#101010"},
				Layers: []thumbtmpl.Layer{{
					Type: thumbtmpl.LayerSubject, Slot: thumbtmpl.SlotSubject1, Mask: thumbtmpl.MaskSubject,
					Anchor: thumbtmpl.AnchorCenter, X: 0.5, Y: 0.5, W: 0.7, H: 0.7,
				}},
			},
		},
	}
	frame := solid(80, 80, color.RGBA{R: 0x22, G: 0x66, B: 0xee, A: 0xff})
	img, rep, err := RenderTemplate(context.Background(), TemplateInput{
		Template: tpl,
		Aspect:   thumbtmpl.Aspect16x9,
		Width:    160,
		Frames:   []image.Image{frame},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := writeTmplPNG(t, "cutout_fallback.png", img)
	mid := got.RGBAAt(got.Bounds().Dx()/2, got.Bounds().Dy()/2)
	if !near(mid, 0x22, 0x66, 0xee) {
		t.Fatalf("fallback did not draw the frame: %+v", mid)
	}
	if !hasWarn(rep.Warnings, thumbtmpl.WarnMissingCutout) {
		t.Fatalf("warnings %+v", rep.Warnings)
	}
	if hasWarn(rep.Warnings, thumbtmpl.WarnUpscale) {
		t.Fatal("nil native was treated as an upscale")
	}
	if len(rep.Frames) != 1 || rep.Frames[0].Cutout || rep.Frames[0].MissingCutoutMode != thumbtmpl.CutoutModeBox {
		t.Fatalf("frame use %+v", rep.Frames)
	}
}

func TestTemplateCutoutHideSkipsLayer(t *testing.T) {
	tpl := thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         "cutout_hide",
		Name:        "Cutout hide",
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: {
				Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#101010"},
				Layers: []thumbtmpl.Layer{{
					Type: thumbtmpl.LayerSubject, Slot: thumbtmpl.SlotSubject1, Mask: thumbtmpl.MaskSubject,
					MissingCutoutMode: thumbtmpl.CutoutModeHide,
					Anchor:            thumbtmpl.AnchorFill,
				}},
			},
		},
	}
	frame := solid(40, 40, color.RGBA{R: 0x22, G: 0x66, B: 0xee, A: 0xff})
	img, rep, err := RenderTemplate(context.Background(), TemplateInput{
		Template: tpl,
		Aspect:   thumbtmpl.Aspect16x9,
		Width:    80,
		Frames:   []image.Image{frame},
	})
	if err != nil {
		t.Fatal(err)
	}
	mid := img.RGBAAt(img.Bounds().Dx()/2, img.Bounds().Dy()/2)
	if !near(mid, 0x10, 0x10, 0x10) {
		t.Fatalf("hide fallback still drew the frame: %+v", mid)
	}
	if !hasWarn(rep.Warnings, thumbtmpl.WarnMissingCutout) || len(rep.Frames) != 1 || rep.Frames[0].MissingCutoutMode != thumbtmpl.CutoutModeHide {
		t.Fatalf("report %+v", rep)
	}
}

func TestTemplateNativeUpscale(t *testing.T) {
	tpl := thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         "upscale",
		Name:        "Upscale",
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: {
				Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#000000"},
				Layers: []thumbtmpl.Layer{{
					Type: thumbtmpl.LayerFrame, Slot: thumbtmpl.SlotSubject1,
					Anchor: thumbtmpl.AnchorCenter, X: 0.5, Y: 0.5, W: 0.8, H: 0.8,
				}},
			},
		},
	}
	frame := solid(64, 64, color.RGBA{R: 0xe0, G: 0x40, B: 0x40, A: 0xff})
	base := TemplateInput{Template: tpl, Aspect: thumbtmpl.Aspect16x9, Width: 160, Frames: []image.Image{frame}}
	small := base
	small.Native = []image.Point{{X: 8, Y: 8}}
	img, rep, err := RenderTemplate(context.Background(), small)
	if err != nil {
		t.Fatal(err)
	}
	mid := img.RGBAAt(img.Bounds().Dx()/2, img.Bounds().Dy()/2)
	if !near(mid, 0xe0, 0x40, 0x40) {
		t.Fatalf("upscale warning skipped the draw: %+v", mid)
	}
	if !hasWarn(rep.Warnings, thumbtmpl.WarnUpscale) {
		t.Fatalf("warnings %+v", rep.Warnings)
	}
	large := base
	large.Native = []image.Point{{X: 4000, Y: 4000}}
	_, rep, err = RenderTemplate(context.Background(), large)
	if err != nil {
		t.Fatal(err)
	}
	if hasWarn(rep.Warnings, thumbtmpl.WarnUpscale) {
		t.Fatalf("downscale was flagged: %+v", rep.Warnings)
	}
}

func TestTemplateTextReplacesHook(t *testing.T) {
	render := func(hook string) *image.RGBA {
		t.Helper()
		tpl := thumbtmpl.Template{
			SpecVersion: thumbtmpl.SpecVersion,
			Key:         "hook_text",
			Name:        "Hook text",
			Variants: map[string]thumbtmpl.Variant{
				thumbtmpl.Aspect16x9: {
					Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#000000"},
					Layers: []thumbtmpl.Layer{{
						Type: thumbtmpl.LayerText, Slot: thumbtmpl.SlotHook, Text: "{hook}",
						Font: "Anton", Fill: "#ff0000", Anchor: thumbtmpl.AnchorTopLeft,
						X: 0.05, Y: 0.1, W: 0.9, H: 0.4, Size: 0.12,
					}},
				},
			},
		}
		img, _, err := RenderTemplate(context.Background(), TemplateInput{
			Template:       tpl,
			Aspect:         thumbtmpl.Aspect16x9,
			Width:          240,
			Hook:           hook,
			Theme:          testTheme(),
			InstalledFonts: thumbtmpl.BundledFonts,
		})
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	short := render("A")
	long := render("WWWWWWW")
	if bytes.Equal(short.Pix, long.Pix) {
		t.Fatal("{hook} was not replaced")
	}
	if !hasRedInk(long) {
		t.Fatal("text layer drew no ink")
	}
}

func TestTemplateShapesAreDistinct(t *testing.T) {
	theme := testTheme()
	const w, h = 90, 70
	bar, err := renderShape(thumbtmpl.Layer{Shape: thumbtmpl.ShapeBar, Color: "#ffcc00"}, w, h, theme)
	if err != nil {
		t.Fatal(err)
	}
	banner, err := renderShape(thumbtmpl.Layer{Shape: thumbtmpl.ShapeBanner, Color: "#ffcc00"}, w, h, theme)
	if err != nil {
		t.Fatal(err)
	}
	circle, err := renderShape(thumbtmpl.Layer{Shape: thumbtmpl.ShapeCircle, Color: "#ffcc00"}, w, h, theme)
	if err != nil {
		t.Fatal(err)
	}
	arrow, err := renderShape(thumbtmpl.Layer{Shape: thumbtmpl.ShapeArrow, Color: "#ffcc00"}, w, h, theme)
	if err != nil {
		t.Fatal(err)
	}
	burst, err := renderShape(thumbtmpl.Layer{Shape: thumbtmpl.ShapeBurst, Color: "#ffcc00"}, w, h, theme)
	if err != nil {
		t.Fatal(err)
	}
	if bar.RGBAAt(0, 0).A != 255 || banner.RGBAAt(0, 0).A != 0 || circle.RGBAAt(0, 0).A != 0 || arrow.RGBAAt(0, 0).A != 0 || burst.RGBAAt(0, 0).A != 0 {
		t.Fatal("bar, banner, circle, arrow, and burst collapsed to one rectangle")
	}
	if arrow.RGBAAt(w/2, h/2).A == 0 || burst.RGBAAt(w/2, h/2).A == 0 || circle.RGBAAt(w/2, h/2).A == 0 {
		t.Fatal("shape center is empty")
	}
	if bytes.Equal(arrow.Pix, burst.Pix) || bytes.Equal(arrow.Pix, circle.Pix) || bytes.Equal(burst.Pix, circle.Pix) || bytes.Equal(banner.Pix, bar.Pix) {
		t.Fatal("shapes are not distinct")
	}
}

func TestTemplateCircleMaskClearsCorner(t *testing.T) {
	tpl := thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         "circle_mask",
		Name:        "Circle mask",
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: {
				Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#000000"},
				Layers: []thumbtmpl.Layer{{
					Type: thumbtmpl.LayerSubject, Slot: thumbtmpl.SlotSubject1, Mask: thumbtmpl.MaskCircle,
					Anchor: thumbtmpl.AnchorCenter, X: 0.5, Y: 0.5, W: 0.6, H: 0.6,
				}},
			},
		},
	}
	frame := solid(120, 120, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	img, _, err := RenderTemplate(context.Background(), TemplateInput{
		Template: tpl, Aspect: thumbtmpl.Aspect16x9, Width: 160, Frames: []image.Image{frame},
	})
	if err != nil {
		t.Fatal(err)
	}
	layer := tpl.Variants[thumbtmpl.Aspect16x9].Layers[0]
	r := thumbtmpl.RectFromAnchor(layer.Anchor, layer.X, layer.Y, layer.W, layer.H, img.Bounds().Dx(), img.Bounds().Dy())
	corner := img.RGBAAt(int(math.Round(r.X)), int(math.Round(r.Y)))
	if corner.R > 10 {
		t.Fatalf("circle mask kept the rect corner: %+v", corner)
	}
	mid := img.RGBAAt(img.Bounds().Dx()/2, img.Bounds().Dy()/2)
	if mid.R < 200 {
		t.Fatalf("circle center lost the frame: %+v", mid)
	}
}

func TestTemplateBobbleHeadScale(t *testing.T) {
	src := solid(100, 100, color.RGBA{R: 0, G: 0, B: 200, A: 255})
	for y := 32; y < 40; y++ {
		for x := 45; x < 55; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 220, G: 0, B: 0, A: 255})
		}
	}
	out := scaleUpperHead(src, 2)
	if out.RGBAAt(50, 24).R < 180 {
		t.Fatalf("upper head was not scaled: %+v", out.RGBAAt(50, 24))
	}
	if out.RGBAAt(50, 80).B < 150 {
		t.Fatalf("body below the chin changed: %+v", out.RGBAAt(50, 80))
	}
}

func TestTemplateBlurAndGradient(t *testing.T) {
	checker := image.NewRGBA(image.Rect(0, 0, 80, 45))
	for y := 0; y < 45; y++ {
		for x := 0; x < 80; x++ {
			c := color.RGBA{A: 255}
			if (x/4+y/4)%2 == 0 {
				c.R, c.G, c.B = 255, 255, 255
			}
			checker.SetRGBA(x, y, c)
		}
	}
	base := thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         "bg",
		Name:        "Background",
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: {Layers: []thumbtmpl.Layer{{
				Type: thumbtmpl.LayerShape, Shape: thumbtmpl.ShapeBar, Color: "#ffffff",
				Anchor: thumbtmpl.AnchorCenter, X: 0.5, Y: 0.5, W: 0.04, H: 0.04,
			}}},
		},
	}
	sharpTpl := base
	sharpVar := sharpTpl.Variants[thumbtmpl.Aspect16x9]
	sharpVar.Background = thumbtmpl.Background{Kind: thumbtmpl.BGFrame}
	sharpTpl.Variants[thumbtmpl.Aspect16x9] = sharpVar
	blurTpl := sharpTpl
	blurVar := sharpVar
	blurVar.Background = thumbtmpl.Background{Kind: thumbtmpl.BGBlurredFrame, Blur: 0.12}
	blurTpl.Variants = map[string]thumbtmpl.Variant{thumbtmpl.Aspect16x9: blurVar}

	sharp, _, err := RenderTemplate(context.Background(), TemplateInput{
		Template: sharpTpl, Aspect: thumbtmpl.Aspect16x9, Width: 80, Frames: []image.Image{checker},
	})
	if err != nil {
		t.Fatal(err)
	}
	blurred, _, err := RenderTemplate(context.Background(), TemplateInput{
		Template: blurTpl, Aspect: thumbtmpl.Aspect16x9, Width: 80, Frames: []image.Image{checker},
	})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(sharp.Pix, blurred.Pix) {
		t.Fatal("blur left the frame unchanged")
	}
	gradTpl := base
	gradVar := base.Variants[thumbtmpl.Aspect16x9]
	gradVar.Background = thumbtmpl.Background{Kind: thumbtmpl.BGGradient, Color: "#000000", Color2: "#ffffff"}
	gradVar.Layers = []thumbtmpl.Layer{{
		Type: thumbtmpl.LayerShape, Shape: thumbtmpl.ShapeBar, Color: "#ff0000",
		Anchor: thumbtmpl.AnchorCenter, X: -0.2, Y: -0.2, W: 0.02, H: 0.02,
	}}
	gradTpl.Variants = map[string]thumbtmpl.Variant{thumbtmpl.Aspect16x9: gradVar}
	grad, _, err := RenderTemplate(context.Background(), TemplateInput{Template: gradTpl, Aspect: thumbtmpl.Aspect16x9, Width: 80})
	if err != nil {
		t.Fatal(err)
	}
	top := grad.RGBAAt(2, 1)
	bot := grad.RGBAAt(2, grad.Bounds().Dy()-2)
	if top.R > 20 || bot.R < 230 {
		t.Fatalf("vertical gradient top %+v bottom %+v", top, bot)
	}
}

func pairStackTemplate() thumbtmpl.Template {
	return thumbtmpl.Template{
		SpecVersion: thumbtmpl.SpecVersion,
		Key:         "pair_stack",
		Name:        "Pair stack",
		Reflow:      thumbtmpl.ReflowStack,
		Variants: map[string]thumbtmpl.Variant{
			thumbtmpl.Aspect16x9: {
				Background: thumbtmpl.Background{Kind: thumbtmpl.BGSolid, Color: "#111111"},
				Layers: []thumbtmpl.Layer{
					{ID: "a", Type: thumbtmpl.LayerSubject, Slot: thumbtmpl.SlotSubject1, Anchor: thumbtmpl.AnchorCenter, X: 0.25, Y: 0.5, W: 0.4, H: 0.8, Z: 1},
					{ID: "b", Type: thumbtmpl.LayerSubject, Slot: thumbtmpl.SlotSubject2, Anchor: thumbtmpl.AnchorCenter, X: 0.75, Y: 0.5, W: 0.4, H: 0.8, Z: 1},
					{ID: "mark", Type: thumbtmpl.LayerShape, Shape: thumbtmpl.ShapeBar, Color: "#ff2a2a", Anchor: thumbtmpl.AnchorCenter, X: 0.5, Y: 0.03, W: 0.2, H: 0.04, Z: 2},
				},
			},
		},
	}
}

func assertPairLayout(t *testing.T, tpl thumbtmpl.Template, aspect string, img *image.RGBA, sideBySide bool) {
	t.Helper()
	v, err := tpl.VariantFor(aspect)
	if err != nil {
		t.Fatal(err)
	}
	var subjects []thumbtmpl.Layer
	var mark *thumbtmpl.Layer
	for i := range v.Layers {
		l := v.Layers[i]
		if l.Type == thumbtmpl.LayerSubject {
			subjects = append(subjects, l)
		}
		if l.Type == thumbtmpl.LayerShape {
			mark = &v.Layers[i]
		}
	}
	if len(subjects) != 2 || mark == nil {
		t.Fatalf("variant layers %+v", v.Layers)
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	x1, y1 := layerCenter(subjects[0], w, h)
	x2, y2 := layerCenter(subjects[1], w, h)
	bg := img.RGBAAt(1, h-2)
	c1 := img.RGBAAt(x1, y1)
	c2 := img.RGBAAt(x2, y2)
	if !farColor(c1, bg) || !farColor(c2, bg) || !farColor(c1, c2) {
		t.Fatalf("%s subject pixels bg %+v a %+v b %+v", aspect, bg, c1, c2)
	}
	if !near(bg, 0x11, 0x11, 0x11) {
		t.Fatalf("%s background %+v", aspect, bg)
	}
	if !near(c2, 0x00, 0xcc, 0x44) {
		t.Fatalf("%s second subject %+v", aspect, c2)
	}
	mx, my := layerCenter(*mark, w, h)
	if !near(img.RGBAAt(mx, my), 0xff, 0x2a, 0x2a) {
		t.Fatalf("%s shape %+v", aspect, img.RGBAAt(mx, my))
	}
	if sideBySide {
		if x2-x1 < w/3 || absInt(y1-y2) > h/10 {
			t.Fatalf("16:9 subjects are not side by side: (%d,%d) (%d,%d)", x1, y1, x2, y2)
		}
		return
	}
	if math.Abs(subjects[0].Y-0.28) > 0.02 || math.Abs(subjects[1].Y-0.72) > 0.02 {
		t.Fatalf("stack positions %+v %+v", subjects[0], subjects[1])
	}
	if y2-y1 < h/3 || absInt(x1-x2) > w/10 {
		t.Fatalf("9:16 subjects are not stacked: (%d,%d) (%d,%d)", x1, y1, x2, y2)
	}
	gap := img.RGBAAt(w/2, (y1+y2)/2)
	if !near(gap, 0x11, 0x11, 0x11) {
		t.Fatalf("stacked subjects are not separated: %+v", gap)
	}
}

func layerCenter(l thumbtmpl.Layer, w, h int) (int, int) {
	r := thumbtmpl.RectFromAnchor(l.Anchor, l.X, l.Y, l.W, l.H, w, h)
	return int(math.Round(r.X + r.W/2)), int(math.Round(r.Y + r.H/2))
}

func writeTmplPNG(t *testing.T, name string, img image.Image) *image.RGBA {
	t.Helper()
	dir := filepath.Join("testdata", "tmpl")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() < 64 {
		t.Fatalf("%s is only %d bytes", path, info.Size())
	}
	f, err = os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoded, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	b := decoded.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), decoded, b.Min, draw.Src)
	return out
}

func hasWarn(ws []thumbtmpl.Warning, code string) bool {
	for _, w := range ws {
		if w.Code == code {
			return true
		}
	}
	return false
}

func farColor(a, b color.RGBA) bool {
	return abs8(a.R, b.R) > 20 || abs8(a.G, b.G) > 20 || abs8(a.B, b.B) > 20
}

func hasRedInk(img *image.RGBA) bool {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.R > 200 && c.G < 30 && c.B < 30 {
				return true
			}
		}
	}
	return false
}

func testTheme() thumbtmpl.Theme {
	return thumbtmpl.Theme{
		Key: "comedy", Name: "Comedy",
		Accent: "#ffcc00", Fill: "#ffffff", Outline: "#000000",
		Fonts: []string{"Anton"},
	}
}
