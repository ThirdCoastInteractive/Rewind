package poster

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

func paintTemplateLayer(dst *image.RGBA, l thumbtmpl.Layer, in TemplateInput) (*thumbtmpl.FrameUse, []thumbtmpl.Warning, *thumbtmpl.Warning, error) {
	if l.Alpha() <= 0 {
		return nil, nil, nil, nil
	}
	switch l.Type {
	case thumbtmpl.LayerSubject, thumbtmpl.LayerFrame, thumbtmpl.LayerBobblehead:
		return paintPhoto(dst, l, in)
	case thumbtmpl.LayerShape:
		return nil, nil, nil, paintShapeLayer(dst, l, in.Theme)
	case thumbtmpl.LayerSticker:
		return nil, nil, nil, paintSticker(dst, l, in)
	case thumbtmpl.LayerText:
		return nil, nil, nil, paintTextLayer(dst, l, in)
	default:
		return nil, nil, nil, fmt.Errorf("type %q is unknown", l.Type)
	}
}

func paintPhoto(dst *image.RGBA, l thumbtmpl.Layer, in TemplateInput) (*thumbtmpl.FrameUse, []thumbtmpl.Warning, *thumbtmpl.Warning, error) {
	b := dst.Bounds()
	box := pixelRect(thumbtmpl.RectFromAnchor(l.Anchor, l.X, l.Y, l.W, l.H, b.Dx(), b.Dy()))
	slot := l.Slot
	if slot == "" {
		slot = thumbtmpl.SlotSubject1
	}
	use := &thumbtmpl.FrameUse{Slot: l.Slot, PersonID: l.Request.PersonID}
	if box.Empty() {
		return use, nil, nil, nil
	}
	src, idx, err := frameBySlot(in.Frames, slot)
	if err != nil {
		return nil, nil, nil, err
	}
	fitted := fitImage(src, box.Dx(), box.Dy(), 0.5, 0.5, photoFit(l))
	var warnings []thumbtmpl.Warning
	if l.Mask == thumbtmpl.MaskSubject {
		cut, ferr := callCutout(in.Cutout, src)
		if ferr != nil || cut == nil {
			mode := l.MissingCutoutMode
			if mode == "" {
				mode = thumbtmpl.CutoutModeBox
			}
			use.MissingCutoutMode = mode
			warnings = append(warnings, thumbtmpl.Warning{
				Code:   thumbtmpl.WarnMissingCutout,
				Detail: "subject cutout used fallback " + mode,
			})
			if mode == thumbtmpl.CutoutModeHide {
				return use, warnings, nil, nil
			}
		} else {
			fitted = fitImage(cut, box.Dx(), box.Dy(), 0.5, 0.5, photoFit(l))
			use.Cutout = true
		}
	} else if err := applyGeomMask(fitted, l.Mask, thumbtmpl.LengthPx(l.MaskRadius, b.Dy())); err != nil {
		return nil, nil, nil, err
	}
	if l.Type == thumbtmpl.LayerBobblehead && l.HeadScale != 0 && l.HeadScale != 1 {
		fitted = scaleUpperHead(fitted, l.HeadScale)
	}
	if l.Grade != nil {
		if err := applyGrade(fitted, *l.Grade, in.Theme); err != nil {
			return nil, nil, nil, err
		}
	}
	if l.Border != nil {
		if err := applyTemplateBorder(fitted, *l.Border, in.Theme); err != nil {
			return nil, nil, nil, err
		}
	}
	if l.Glow.Width > 0 {
		halo, pad, err := photoHalo(fitted, l.Glow, b.Dy(), in.Theme)
		if err != nil {
			return nil, nil, nil, err
		}
		compositeLayer(dst, halo, box.Inset(-pad), l.Rotation, l.Alpha())
	}
	compositeLayer(dst, fitted, box, l.Rotation, l.Alpha())
	var up *thumbtmpl.Warning
	if warn := upscaleWarning(slot, in.Native, idx, box.Dx(), box.Dy()); len(warn) > 0 {
		up = &warn[0]
	}
	return use, warnings, up, nil
}

func photoHalo(src *image.RGBA, glow thumbtmpl.FX, canvasH int, theme thumbtmpl.Theme) (*image.RGBA, int, error) {
	c, err := resolveNRGBA(glow.Color, theme, color.NRGBA{R: 255, G: 220, A: 255})
	if err != nil {
		return nil, 0, fmt.Errorf("glow: %w", err)
	}
	c.A = 255
	pad := int(math.Ceil(thumbtmpl.LengthPx(glow.Width, canvasH)))
	if pad < 1 {
		pad = 1
	}
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx()+pad*2, b.Dy()+pad*2))
	for _, shift := range []image.Point{{-pad, 0}, {pad, 0}, {0, -pad}, {0, pad}, {-pad, -pad}, {pad, -pad}, {-pad, pad}, {pad, pad}} {
		blitAlphaColor(out, src, pad+shift.X, pad+shift.Y, c)
	}
	return out, pad, nil
}

func blitAlphaColor(dst, src *image.RGBA, ox, oy int, c color.NRGBA) {
	if dst == nil || src == nil {
		return
	}
	sb := src.Bounds()
	db := dst.Bounds()
	for y := sb.Min.Y; y < sb.Max.Y; y++ {
		for x := sb.Min.X; x < sb.Max.X; x++ {
			a := src.Pix[src.PixOffset(x, y)+3]
			if a == 0 {
				continue
			}
			dx := ox + (x - sb.Min.X)
			dy := oy + (y - sb.Min.Y)
			if dx < db.Min.X || dy < db.Min.Y || dx >= db.Max.X || dy >= db.Max.Y {
				continue
			}
			i := dst.PixOffset(dx, dy)
			if a <= dst.Pix[i+3] {
				continue
			}
			dst.Pix[i] = c.R
			dst.Pix[i+1] = c.G
			dst.Pix[i+2] = c.B
			dst.Pix[i+3] = a
		}
	}
}

func callCutout(fn func(image.Image) (image.Image, error), src image.Image) (image.Image, error) {
	if fn == nil {
		return nil, fmt.Errorf("cutout is nil")
	}
	return fn(src)
}

func paintShapeLayer(dst *image.RGBA, l thumbtmpl.Layer, theme thumbtmpl.Theme) error {
	b := dst.Bounds()
	box := pixelRect(thumbtmpl.RectFromAnchor(l.Anchor, l.X, l.Y, l.W, l.H, b.Dx(), b.Dy()))
	if box.Empty() {
		return nil
	}
	shape, err := renderShape(l, box.Dx(), box.Dy(), theme)
	if err != nil {
		return err
	}
	compositeLayer(dst, shape, box, l.Rotation, l.Alpha())
	return nil
}

func paintSticker(dst *image.RGBA, l thumbtmpl.Layer, in TemplateInput) error {
	if in.OpenAsset == nil {
		return fmt.Errorf("sticker %q: no asset opener", l.Asset)
	}
	src, err := in.OpenAsset(thumbtmpl.AssetSticker, l.Pack, l.Asset)
	if err != nil {
		return fmt.Errorf("sticker %q: %w", l.Asset, err)
	}
	if src == nil {
		return fmt.Errorf("sticker %q: empty image", l.Asset)
	}
	b := dst.Bounds()
	box := pixelRect(thumbtmpl.RectFromAnchor(l.Anchor, l.X, l.Y, l.W, l.H, b.Dx(), b.Dy()))
	if box.Empty() {
		return nil
	}
	fit := l.Fit
	if fit == "" {
		fit = "contain"
	}
	compositeLayer(dst, fitImage(src, box.Dx(), box.Dy(), 0.5, 0.5, fit), box, l.Rotation, l.Alpha())
	return nil
}

func paintTextLayer(dst *image.RGBA, l thumbtmpl.Layer, in TemplateInput) error {
	fontName, err := resolveLayerFont(l, in)
	if err != nil {
		return err
	}
	b := dst.Bounds()
	box := pixelRect(thumbtmpl.RectFromAnchor(l.Anchor, l.X, l.Y, l.W, l.H, b.Dx(), b.Dy()))
	if box.Empty() {
		return nil
	}
	style, err := hookStyle(l, fontName, b.Dy(), in.Theme)
	if err != nil {
		return err
	}
	text := templateText(l.Text, in)
	glyph, err := DrawHook(text, style, box.Dx(), box.Dy())
	if err != nil {
		return err
	}
	compositeLayer(dst, glyph, box, l.Rotation, l.Alpha())
	return nil
}

func resolveLayerFont(l thumbtmpl.Layer, in TemplateInput) (string, error) {
	name, err := thumbtmpl.ResolveFont(l.Font, in.Theme)
	if err != nil {
		return "", err
	}
	if err := thumbtmpl.FontAllowed(name, in.InstalledFonts); err != nil {
		return "", err
	}
	return name, nil
}

func hookStyle(l thumbtmpl.Layer, fontName string, canvasH int, theme thumbtmpl.Theme) (HookStyle, error) {
	size := l.Size
	if size == 0 {
		size = thumbtmpl.HookDefaultSizeFrac
	}
	fill, err := resolveNRGBA(l.Fill, theme, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	if err != nil {
		return HookStyle{}, err
	}
	fill2, err := resolveNRGBA(l.Fill2, theme, fill)
	if err != nil {
		return HookStyle{}, err
	}
	stroke, err := resolveNRGBA(l.Stroke.Color, theme, color.NRGBA{A: 255})
	if err != nil {
		return HookStyle{}, err
	}
	shadow, err := resolveNRGBA(l.Shadow.Color, theme, color.NRGBA{A: 180})
	if err != nil {
		return HookStyle{}, err
	}
	glow, err := resolveNRGBA(l.Glow.Color, theme, fill)
	if err != nil {
		return HookStyle{}, err
	}
	maxLines := l.MaxLines
	if maxLines == 0 {
		maxLines = thumbtmpl.HookMaxLines
	}
	style := HookStyle{
		Font:        fontName,
		SizePx:      thumbtmpl.LengthPx(size, canvasH),
		Fill:        fill,
		Fill2:       fill2,
		MaxLines:    maxLines,
		Align:       l.Align,
		StrokeColor: stroke,
		StrokePx:    thumbtmpl.LengthPx(l.Stroke.Width, canvasH),
		ShadowColor: shadow,
		ShadowPx:    thumbtmpl.LengthPx(l.Shadow.Width, canvasH),
		ShadowDX:    thumbtmpl.LengthPx(l.Shadow.DX, canvasH),
		ShadowDY:    thumbtmpl.LengthPx(l.Shadow.DY, canvasH),
		GlowColor:   glow,
		GlowPx:      thumbtmpl.LengthPx(l.Glow.Width, canvasH),
	}
	if l.Highlight != nil {
		hi, err := resolveNRGBA(l.Highlight.Color, theme, color.NRGBA{A: 255})
		if err != nil {
			return HookStyle{}, err
		}
		style.Highlight = hi
		style.HighlightPadPx = thumbtmpl.LengthPx(l.Highlight.Pad, canvasH)
	}
	if l.Emphasis != nil {
		style.EmphasisWord = l.Emphasis.Word
		style.EmphasisIndex = l.Emphasis.Index
		style.EmphasisScale = l.Emphasis.Scale
		if strings.TrimSpace(l.Emphasis.Color) != "" {
			c, err := resolveNRGBA(l.Emphasis.Color, theme, fill)
			if err != nil {
				return HookStyle{}, err
			}
			style.EmphasisColor = c
		}
	}
	return style, nil
}

func templateText(s string, in TemplateInput) string {
	s = strings.ReplaceAll(s, "{hook2}", in.Hook2)
	s = strings.ReplaceAll(s, "{hook}", in.Hook)
	s = strings.ReplaceAll(s, "{show_name}", in.ShowName)
	return s
}

func renderShape(l thumbtmpl.Layer, w, h int, theme thumbtmpl.Theme) (*image.RGBA, error) {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	spec := l.Color
	if spec == "" {
		spec = "{" + thumbtmpl.TokenAccent + "}"
	}
	c, err := resolveNRGBA(spec, theme, color.NRGBA{R: 255, G: 204, B: 0, A: 255})
	if err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	inside := shapeContains(l.Shape)
	if inside == nil {
		return nil, fmt.Errorf("shape %q is unknown", l.Shape)
	}
	for y := 0; y < h; y++ {
		ny := (float64(y) + 0.5) / float64(h)
		for x := 0; x < w; x++ {
			nx := (float64(x) + 0.5) / float64(w)
			if !inside(nx, ny) {
				continue
			}
			i := img.PixOffset(x, y)
			img.Pix[i] = c.R
			img.Pix[i+1] = c.G
			img.Pix[i+2] = c.B
			img.Pix[i+3] = 255
		}
	}
	return img, nil
}

func shapeContains(kind string) func(nx, ny float64) bool {
	switch kind {
	case thumbtmpl.ShapeBar:
		return func(nx, ny float64) bool { return nx >= 0 && ny >= 0 && nx <= 1 && ny <= 1 }
	case thumbtmpl.ShapeBanner:
		return inBanner
	case thumbtmpl.ShapeCircle:
		return inEllipse
	case thumbtmpl.ShapeArrow:
		return inArrow
	case thumbtmpl.ShapeBurst:
		return inBurst
	default:
		return nil
	}
}

func inBanner(nx, ny float64) bool {
	if ny < 0.16 || ny > 0.84 {
		return false
	}
	// Pointed ends. The middle is a band; the corners of the rect stay clear.
	inset := 0.14 * math.Abs(ny-0.5) / 0.34
	return nx >= inset && nx <= 1-inset
}

func inEllipse(nx, ny float64) bool {
	dx := (nx - 0.5) / 0.5
	dy := (ny - 0.5) / 0.5
	return dx*dx+dy*dy <= 1
}

func inArrow(nx, ny float64) bool {
	if nx >= 0 && nx <= 0.62 && ny >= 0.34 && ny <= 0.66 {
		return true
	}
	return inTri(nx, ny, 0.42, 0.04, 0.98, 0.50, 0.42, 0.96)
}

func inBurst(nx, ny float64) bool {
	dx, dy := nx-0.5, ny-0.5
	r := math.Hypot(dx, dy)
	if r == 0 {
		return true
	}
	ang := math.Atan2(dy, dx)
	const spikes = 12.0
	cycle := math.Mod((ang+math.Pi/2)/(2*math.Pi)*spikes+spikes, spikes)
	frac := cycle - math.Floor(cycle)
	// 1 on a spike, 0 in a valley.
	peak := math.Abs(frac-0.5) * 2
	limit := 0.18 + (0.50-0.18)*peak
	return r <= limit+1e-6
}

func inTri(px, py, ax, ay, bx, by, cx, cy float64) bool {
	d := (by-cy)*(ax-cx) + (cx-bx)*(ay-cy)
	if d == 0 {
		return false
	}
	u := ((by-cy)*(px-cx) + (cx-bx)*(py-cy)) / d
	v := ((cy-ay)*(px-cx) + (ax-cx)*(py-cy)) / d
	w := 1 - u - v
	return u >= -1e-6 && v >= -1e-6 && w >= -1e-6
}

func applyGeomMask(img *image.RGBA, kind string, radiusPx float64) error {
	if img == nil || kind == "" {
		return nil
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 1 || h < 1 {
		return nil
	}
	var cover func(x, y int) uint8
	switch kind {
	case thumbtmpl.MaskCircle:
		cover = func(x, y int) uint8 { return circleMask(x, y, w, h) }
	case thumbtmpl.MaskRounded:
		cover = func(x, y int) uint8 { return roundedMask(x, y, w, h, radiusPx) }
	case thumbtmpl.MaskTorn:
		cover = func(x, y int) uint8 { return tornMask(x, y, w, h) }
	case thumbtmpl.MaskFace:
		cover = func(x, y int) uint8 { return faceMask(x, y, w, h) }
	default:
		return fmt.Errorf("mask %q is unknown", kind)
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			scaleCover(img, b.Min.X+x, b.Min.Y+y, cover(x, y))
		}
	}
	return nil
}

func circleMask(x, y, w, h int) uint8 {
	cx := float64(w) / 2
	cy := float64(h) / 2
	r := math.Min(cx, cy)
	dx := float64(x) + 0.5 - cx
	dy := float64(y) + 0.5 - cy
	if dx*dx+dy*dy <= r*r {
		return 255
	}
	return 0
}

func faceMask(x, y, w, h int) uint8 {
	rx := float64(w) / 2
	ry := float64(h) / 2
	if rx <= 0 || ry <= 0 {
		return 0
	}
	dx := (float64(x) + 0.5 - rx) / rx
	dy := (float64(y) + 0.5 - ry) / ry
	if dx*dx+dy*dy <= 1 {
		return 255
	}
	return 0
}

func roundedMask(x, y, w, h int, radius float64) uint8 {
	if radius < 1 {
		return 255
	}
	maxR := math.Min(float64(w), float64(h)) / 2
	if radius > maxR {
		radius = maxR
	}
	fx := float64(x) + 0.5
	fy := float64(y) + 0.5
	dx, dy := 0.0, 0.0
	if fx < radius {
		dx = radius - fx
	} else if fx > float64(w)-radius {
		dx = fx - (float64(w) - radius)
	}
	if fy < radius {
		dy = radius - fy
	} else if fy > float64(h)-radius {
		dy = fy - (float64(h) - radius)
	}
	if dx == 0 && dy == 0 || dx*dx+dy*dy <= radius*radius {
		return 255
	}
	return 0
}

func tornMask(x, y, w, h int) uint8 {
	if w < 2 || h < 2 {
		return 255
	}
	nx := float64(x) / float64(w-1)
	ny := float64(y) / float64(h-1)
	jag := func(t float64) float64 {
		s := math.Mod(t*11, 1)
		if s < 0 {
			s += 1
		}
		if s > 0.5 {
			s = 1 - s
		}
		return 0.02 + 0.16*s
	}
	if nx < jag(ny) || nx > 1-jag(ny+0.37) || ny < jag(nx+0.2) || ny > 1-jag(nx+0.55) {
		return 0
	}
	return 255
}

func scaleCover(img *image.RGBA, x, y int, cover uint8) {
	i := img.PixOffset(x, y)
	if cover == 255 {
		return
	}
	if cover == 0 {
		img.Pix[i] = 0
		img.Pix[i+1] = 0
		img.Pix[i+2] = 0
		img.Pix[i+3] = 0
		return
	}
	img.Pix[i] = uint8(uint32(img.Pix[i]) * uint32(cover) / 255)
	img.Pix[i+1] = uint8(uint32(img.Pix[i+1]) * uint32(cover) / 255)
	img.Pix[i+2] = uint8(uint32(img.Pix[i+2]) * uint32(cover) / 255)
	img.Pix[i+3] = uint8(uint32(img.Pix[i+3]) * uint32(cover) / 255)
}

// scaleUpperHead enlarges the top 40% around the chin. The body below stays put.
func scaleUpperHead(src *image.RGBA, headScale float64) *image.RGBA {
	if src == nil || headScale == 0 || headScale == 1 {
		return src
	}
	b := src.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, src, b.Min, draw.Src)
	chinX := float64(b.Min.X) + float64(b.Dx())/2
	chinY := float64(b.Min.Y) + 0.40*float64(b.Dy())
	yEnd := int(math.Ceil(chinY))
	if yEnd > b.Max.Y {
		yEnd = b.Max.Y
	}
	for y := b.Min.Y; y < yEnd; y++ {
		sy := chinY + (float64(y)-chinY)/headScale
		for x := b.Min.X; x < b.Max.X; x++ {
			sx := chinX + (float64(x)-chinX)/headScale
			r, g, bl, a := sampleBilinear(src, sx, sy)
			i := dst.PixOffset(x, y)
			dst.Pix[i] = r
			dst.Pix[i+1] = g
			dst.Pix[i+2] = bl
			dst.Pix[i+3] = a
		}
	}
	return dst
}

func compositeLayer(dst *image.RGBA, content *image.RGBA, box image.Rectangle, rotation, opacity float64) {
	if dst == nil || content == nil || opacity <= 0 || box.Empty() {
		return
	}
	if rotation == 0 {
		drawOpacity(dst, content, box, opacity)
		return
	}
	layer := image.NewRGBA(dst.Bounds())
	draw.Draw(layer, box, content, content.Bounds().Min, draw.Src)
	rotated := rotateCutout(layer, box, rotation)
	drawOpacity(dst, rotated, dst.Bounds(), opacity)
}

func drawOpacity(dst, src *image.RGBA, box image.Rectangle, opacity float64) {
	if opacity <= 0 || src == nil {
		return
	}
	if opacity >= 1 {
		draw.Draw(dst, box, src, src.Bounds().Min, draw.Over)
		return
	}
	a := uint8(math.Round(opacity * 255))
	if a == 0 {
		return
	}
	draw.DrawMask(dst, box, src, src.Bounds().Min, image.NewUniform(color.Alpha{A: a}), image.Point{}, draw.Over)
}

func pixelRect(r thumbtmpl.Rect) image.Rectangle {
	x0 := int(math.Round(r.X))
	y0 := int(math.Round(r.Y))
	x1 := int(math.Round(r.X + r.W))
	y1 := int(math.Round(r.Y + r.H))
	return image.Rect(x0, y0, x1, y1)
}

func frameIndex(slot string) int {
	switch slot {
	case thumbtmpl.SlotSubject2:
		return 1
	case thumbtmpl.SlotSubject3:
		return 2
	default:
		return 0
	}
}

func frameBySlot(frames []image.Image, slot string) (image.Image, int, error) {
	idx := frameIndex(slot)
	if idx >= len(frames) || frames[idx] == nil {
		name := slot
		if name == "" {
			name = thumbtmpl.SlotSubject1
		}
		return nil, idx, fmt.Errorf("frame %s is missing", name)
	}
	return frames[idx], idx, nil
}

func photoFit(l thumbtmpl.Layer) string {
	if l.Fit == "contain" {
		return "contain"
	}
	return "cover"
}

func upscaleWarning(slot string, native []image.Point, idx, dw, dh int) []thumbtmpl.Warning {
	if idx < 0 || idx >= len(native) {
		return nil
	}
	sw, sh := native[idx].X, native[idx].Y
	if !thumbtmpl.Upscaled(sw, sh, dw, dh) {
		return nil
	}
	if slot == "" {
		slot = thumbtmpl.SlotSubject1
	}
	return []thumbtmpl.Warning{{
		Code:   thumbtmpl.WarnUpscale,
		Detail: fmt.Sprintf("%s is %dx%d drawn at %dx%d", slot, sw, sh, dw, dh),
	}}
}

func resolveNRGBA(v string, theme thumbtmpl.Theme, defaultColor color.NRGBA) (color.NRGBA, error) {
	if strings.TrimSpace(v) == "" {
		return defaultColor, nil
	}
	s, err := thumbtmpl.ResolveColor(v, theme)
	if err != nil {
		return color.NRGBA{}, err
	}
	if s == "" {
		return defaultColor, nil
	}
	return parseHex(s, defaultColor), nil
}
