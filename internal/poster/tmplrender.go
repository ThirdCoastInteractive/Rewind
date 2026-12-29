package poster

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"sort"

	"go.opentelemetry.io/otel/attribute"

	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

// TemplateInput is the composition, copy, and frames for one template render.
type TemplateInput struct {
	// Template is the fraction composition. Aspect selects the variant.
	Template thumbtmpl.Template
	// Aspect is 16:9, 9:16, 1:1, or 4:5.
	Aspect string
	// Width is the canvas width in pixels. Zero uses the aspect default.
	Width int
	// Hook replaces {hook} in text layers.
	Hook string
	// Hook2 replaces {hook2} in text layers.
	Hook2 string
	// ShowName replaces {show_name} in text layers.
	ShowName string
	// Theme resolves {accent}, {fill}, {outline}, and {font}.
	Theme thumbtmpl.Theme
	// Frames are slot images. Index 0 is subject_1, then subject_2 and subject_3.
	Frames []image.Image
	// Native is the source pixel size of each frame, in the same order as Frames.
	// A drawn rect larger than Native on either axis adds WarnUpscale.
	Native []image.Point
	// Cutout extracts a subject. A nil func or an error uses the layer fallback.
	Cutout func(image.Image) (image.Image, error)
	// OpenAsset loads stickers and textures. Texture requests use an empty pack.
	OpenAsset func(kind, pack, key string) (image.Image, error)
	// InstalledFonts are the families a text layer may name. Unknown is an error.
	InstalledFonts []string
}

// RenderTemplate paints in onto an RGBA canvas and returns a report.
// A missing or uninstalled text font is an error. PNGURL is left empty.
// Cutout fallback, upscale, and legibility results are warnings, not errors.
func RenderTemplate(ctx context.Context, in TemplateInput) (img *image.RGBA, report thumbtmpl.RenderReport, err error) {
	ctx, end := observability.Start(ctx, "poster.template",
		attribute.String("poster.template", in.Template.Key),
		attribute.String("poster.aspect", in.Aspect),
	)
	defer func() { end(err) }()
	if err := ctx.Err(); err != nil {
		return nil, thumbtmpl.RenderReport{}, err
	}
	cw, ch, err := thumbtmpl.Canvas(in.Aspect, in.Width)
	if err != nil {
		return nil, thumbtmpl.RenderReport{}, err
	}
	variant, err := in.Template.VariantFor(in.Aspect)
	if err != nil {
		return nil, thumbtmpl.RenderReport{}, err
	}
	if err := checkTextFonts(variant.Layers, in); err != nil {
		return nil, thumbtmpl.RenderReport{}, err
	}

	dst := image.NewRGBA(image.Rect(0, 0, cw, ch))
	bgUp, err := paintBackground(dst, variant.Background, in)
	if err != nil {
		return nil, thumbtmpl.RenderReport{}, err
	}

	var uses []thumbtmpl.FrameUse
	var warnings []thumbtmpl.Warning
	var upscale []thumbtmpl.Warning
	upscale = append(upscale, bgUp...)
	for _, item := range orderedLayers(variant.Layers) {
		if err := ctx.Err(); err != nil {
			return nil, thumbtmpl.RenderReport{}, err
		}
		use, warn, up, err := paintTemplateLayer(dst, item.layer, in)
		if err != nil {
			return nil, thumbtmpl.RenderReport{}, fmt.Errorf("layer %s: %w", layerName(item.layer, item.index), err)
		}
		warnings = append(warnings, warn...)
		if up != nil {
			upscale = append(upscale, *up)
		}
		if use != nil {
			uses = append(uses, *use)
		}
	}
	if err := applyGlobalLook(dst, variant.Global, in.Theme); err != nil {
		return nil, thumbtmpl.RenderReport{}, err
	}
	warnings = append(warnings, Legibility(dst, in.Aspect, hookFraction(variant.Layers, cw, ch))...)
	warnings = append(warnings, upscale...)
	return dst, thumbtmpl.RenderReport{
		TemplateKey: in.Template.Key,
		Aspect:      in.Aspect,
		Width:       cw,
		Height:      ch,
		Frames:      uses,
		Warnings:    warnings,
	}, nil
}

type orderedLayer struct {
	index int
	layer thumbtmpl.Layer
}

func orderedLayers(layers []thumbtmpl.Layer) []orderedLayer {
	out := make([]orderedLayer, len(layers))
	for i, l := range layers {
		out[i] = orderedLayer{index: i, layer: l}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].layer.Z != out[b].layer.Z {
			return out[a].layer.Z < out[b].layer.Z
		}
		return out[a].index < out[b].index
	})
	return out
}

func checkTextFonts(layers []thumbtmpl.Layer, in TemplateInput) error {
	for i, l := range layers {
		if l.Type != thumbtmpl.LayerText {
			continue
		}
		if _, err := resolveLayerFont(l, in); err != nil {
			return fmt.Errorf("layer %s: %w", layerName(l, i), err)
		}
	}
	return nil
}

func layerName(l thumbtmpl.Layer, index int) string {
	if l.ID != "" {
		return l.ID
	}
	return fmt.Sprintf("%d", index)
}

func paintBackground(dst *image.RGBA, bg thumbtmpl.Background, in TemplateInput) ([]thumbtmpl.Warning, error) {
	b := dst.Bounds()
	cw, ch := b.Dx(), b.Dy()
	switch bg.Kind {
	case thumbtmpl.BGSolid:
		c, err := resolveNRGBA(bg.Color, in.Theme, color.NRGBA{A: 255})
		if err != nil {
			return nil, fmt.Errorf("background: %w", err)
		}
		fillNRGBA(dst, c)
		return nil, nil
	case thumbtmpl.BGGradient:
		top, err := resolveNRGBA(bg.Color, in.Theme, color.NRGBA{A: 255})
		if err != nil {
			return nil, fmt.Errorf("background: %w", err)
		}
		bot, err := resolveNRGBA(bg.Color2, in.Theme, top)
		if err != nil {
			return nil, fmt.Errorf("background: %w", err)
		}
		fillVerticalGradient(dst, top, bot)
		return nil, nil
	case thumbtmpl.BGTexture:
		if in.OpenAsset == nil {
			return nil, fmt.Errorf("texture %q: no asset opener", bg.Texture)
		}
		tex, err := in.OpenAsset(thumbtmpl.AssetTexture, "", bg.Texture)
		if err != nil {
			return nil, fmt.Errorf("texture %q: %w", bg.Texture, err)
		}
		if tex == nil {
			return nil, fmt.Errorf("texture %q: empty image", bg.Texture)
		}
		draw.Draw(dst, b, fitImage(tex, cw, ch, 0.5, 0.5, "cover"), image.Point{}, draw.Src)
		return nil, nil
	case thumbtmpl.BGFrame, thumbtmpl.BGBlurredFrame:
		slot := bg.FrameSlot
		if slot == "" {
			slot = thumbtmpl.SlotSubject1
		}
		src, idx, err := frameBySlot(in.Frames, slot)
		if err != nil {
			return nil, fmt.Errorf("background: %w", err)
		}
		fitted := fitImage(src, cw, ch, 0.5, 0.5, "cover")
		if bg.Kind == thumbtmpl.BGBlurredFrame || bg.Blur > 0 {
			fitted = boxBlur(fitted, blurRadius(bg.Blur, cw, ch))
		}
		draw.Draw(dst, b, fitted, fitted.Bounds().Min, draw.Src)
		return upscaleWarning(slot, in.Native, idx, cw, ch), nil
	default:
		return nil, fmt.Errorf("background %q is unknown", bg.Kind)
	}
}

func blurRadius(frac float64, cw, ch int) int {
	if frac <= 0 {
		return 0
	}
	short := cw
	if ch < short {
		short = ch
	}
	return int(math.Round(frac * float64(short)))
}

func fillNRGBA(img *image.RGBA, c color.NRGBA) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i] = c.R
			img.Pix[i+1] = c.G
			img.Pix[i+2] = c.B
			img.Pix[i+3] = c.A
		}
	}
}

func fillVerticalGradient(img *image.RGBA, top, bot color.NRGBA) {
	b := img.Bounds()
	h := b.Dy()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		t := 0.0
		if h > 1 {
			t = float64(y-b.Min.Y) / float64(h-1)
		}
		c := lerpNRGBA(top, bot, t)
		for x := b.Min.X; x < b.Max.X; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i] = c.R
			img.Pix[i+1] = c.G
			img.Pix[i+2] = c.B
			img.Pix[i+3] = 255
		}
	}
}

// boxBlur is a separable average. Radius is pixels. Zero returns src.
// Thumbnail blur stays in process; it does not call ffmpeg.
func boxBlur(src *image.RGBA, radius int) *image.RGBA {
	if src == nil || radius < 1 {
		return src
	}
	return blurVertical(blurHorizontal(src, radius), radius)
}

func blurHorizontal(src *image.RGBA, radius int) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	w, h := b.Dx(), b.Dy()
	prefix := make([][4]int, w+1)
	for y := 0; y < h; y++ {
		py := b.Min.Y + y
		for x := 0; x < w; x++ {
			i := src.PixOffset(b.Min.X+x, py)
			prefix[x+1][0] = prefix[x][0] + int(src.Pix[i])
			prefix[x+1][1] = prefix[x][1] + int(src.Pix[i+1])
			prefix[x+1][2] = prefix[x][2] + int(src.Pix[i+2])
			prefix[x+1][3] = prefix[x][3] + int(src.Pix[i+3])
		}
		for x := 0; x < w; x++ {
			l, r := x-radius, x+radius
			if l < 0 {
				l = 0
			}
			if r >= w {
				r = w - 1
			}
			n := r - l + 1
			i := dst.PixOffset(b.Min.X+x, py)
			dst.Pix[i] = uint8((prefix[r+1][0] - prefix[l][0]) / n)
			dst.Pix[i+1] = uint8((prefix[r+1][1] - prefix[l][1]) / n)
			dst.Pix[i+2] = uint8((prefix[r+1][2] - prefix[l][2]) / n)
			dst.Pix[i+3] = uint8((prefix[r+1][3] - prefix[l][3]) / n)
		}
	}
	return dst
}

func blurVertical(src *image.RGBA, radius int) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	w, h := b.Dx(), b.Dy()
	prefix := make([][4]int, h+1)
	for x := 0; x < w; x++ {
		px := b.Min.X + x
		for y := 0; y < h; y++ {
			i := src.PixOffset(px, b.Min.Y+y)
			prefix[y+1][0] = prefix[y][0] + int(src.Pix[i])
			prefix[y+1][1] = prefix[y][1] + int(src.Pix[i+1])
			prefix[y+1][2] = prefix[y][2] + int(src.Pix[i+2])
			prefix[y+1][3] = prefix[y][3] + int(src.Pix[i+3])
		}
		for y := 0; y < h; y++ {
			l, r := y-radius, y+radius
			if l < 0 {
				l = 0
			}
			if r >= h {
				r = h - 1
			}
			n := r - l + 1
			i := dst.PixOffset(px, b.Min.Y+y)
			dst.Pix[i] = uint8((prefix[r+1][0] - prefix[l][0]) / n)
			dst.Pix[i+1] = uint8((prefix[r+1][1] - prefix[l][1]) / n)
			dst.Pix[i+2] = uint8((prefix[r+1][2] - prefix[l][2]) / n)
			dst.Pix[i+3] = uint8((prefix[r+1][3] - prefix[l][3]) / n)
		}
	}
	return dst
}

func hookFraction(layers []thumbtmpl.Layer, cw, ch int) thumbtmpl.Rect {
	for _, l := range layers {
		if l.Type == thumbtmpl.LayerText && l.Slot == thumbtmpl.SlotHook {
			px := thumbtmpl.RectFromAnchor(l.Anchor, l.X, l.Y, l.W, l.H, cw, ch)
			return thumbtmpl.Rect{
				X: px.X / float64(cw),
				Y: px.Y / float64(ch),
				W: px.W / float64(cw),
				H: px.H / float64(ch),
			}
		}
	}
	return thumbtmpl.Rect{}
}
