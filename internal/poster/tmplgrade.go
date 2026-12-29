package poster

import (
	"fmt"
	"image"
	"image/color"
	"math"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

func applyGlobalLook(img *image.RGBA, g thumbtmpl.Global, theme thumbtmpl.Theme) error {
	if img == nil {
		return nil
	}
	if err := applyGrade(img, g.Grade, theme); err != nil {
		return err
	}
	applyVignette(img, g.Vignette)
	applyGrain(img, g.Grain)
	return applyTemplateBorder(img, g.Border, theme)
}

func applyGrade(img *image.RGBA, g thumbtmpl.Grade, theme thumbtmpl.Theme) error {
	if g.Kind == "" || g.Kind == thumbtmpl.GradeNone || g.Amount <= 0 {
		return nil
	}
	amount := g.Amount
	if amount > 1 {
		amount = 1
	}
	var shadow, highlight color.NRGBA
	if g.Kind == thumbtmpl.GradeDuotone {
		var err error
		shadow, err = resolveNRGBA(g.Shadow, theme, color.NRGBA{R: 0, G: 0, B: 40, A: 255})
		if err != nil {
			return fmt.Errorf("duotone: %w", err)
		}
		highlight, err = resolveNRGBA(g.Highlight, theme, color.NRGBA{R: 255, G: 220, B: 80, A: 255})
		if err != nil {
			return fmt.Errorf("duotone: %w", err)
		}
	} else if g.Kind != thumbtmpl.GradeSaturation && g.Kind != thumbtmpl.GradeContrast && g.Kind != thumbtmpl.GradeBW {
		return fmt.Errorf("grade %q is unknown", g.Kind)
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			i := img.PixOffset(x, y)
			a := img.Pix[i+3]
			if a == 0 {
				continue
			}
			r, gch, bl := straightRGB(img.Pix[i], img.Pix[i+1], img.Pix[i+2], a)
			nr, ng, nb := gradeStraight(r, gch, bl, g.Kind, amount, shadow, highlight)
			writePremul(img, i, nr, ng, nb, a)
		}
	}
	return nil
}

func gradeStraight(r, g, b uint8, kind string, amount float64, shadow, highlight color.NRGBA) (uint8, uint8, uint8) {
	rf, gf, bf := float64(r), float64(g), float64(b)
	y := 0.299*rf + 0.587*gf + 0.114*bf
	var nr, ng, nb float64
	switch kind {
	case thumbtmpl.GradeSaturation:
		boost := 1 + amount
		nr = y + (rf-y)*boost
		ng = y + (gf-y)*boost
		nb = y + (bf-y)*boost
	case thumbtmpl.GradeContrast:
		factor := 1 + 0.75*amount
		nr = (rf-128)*factor + 128
		ng = (gf-128)*factor + 128
		nb = (bf-128)*factor + 128
	case thumbtmpl.GradeBW:
		nr = y + (rf-y)*(1-amount)
		ng = y + (gf-y)*(1-amount)
		nb = y + (bf-y)*(1-amount)
	case thumbtmpl.GradeDuotone:
		t := y / 255
		nr = lerp(rf, float64(shadow.R)+(float64(highlight.R)-float64(shadow.R))*t, amount)
		ng = lerp(gf, float64(shadow.G)+(float64(highlight.G)-float64(shadow.G))*t, amount)
		nb = lerp(bf, float64(shadow.B)+(float64(highlight.B)-float64(shadow.B))*t, amount)
	default:
		return r, g, b
	}
	return u8(nr), u8(ng), u8(nb)
}

func applyVignette(img *image.RGBA, amount float64) {
	if img == nil || amount <= 0 {
		return
	}
	if amount > 1 {
		amount = 1
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 2 || h < 2 {
		return
	}
	cx := float64(b.Min.X) + float64(w-1)/2
	cy := float64(b.Min.Y) + float64(h-1)/2
	maxD := math.Hypot(cx-float64(b.Min.X), cy-float64(b.Min.Y))
	if maxD <= 0 {
		return
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			d := math.Hypot(float64(x)-cx, float64(y)-cy) / maxD
			if d > 1 {
				d = 1
			}
			t := 0.0
			if d > 0.45 {
				t = (d - 0.45) / 0.55
			}
			t = t * t * (3 - 2*t)
			shade := 1 - amount*0.75*t
			i := img.PixOffset(x, y)
			img.Pix[i] = scaleShade(img.Pix[i], shade)
			img.Pix[i+1] = scaleShade(img.Pix[i+1], shade)
			img.Pix[i+2] = scaleShade(img.Pix[i+2], shade)
		}
	}
}

func applyGrain(img *image.RGBA, amount float64) {
	if img == nil || amount <= 0 {
		return
	}
	if amount > 1 {
		amount = 1
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			i := img.PixOffset(x, y)
			a := img.Pix[i+3]
			if a == 0 {
				continue
			}
			d := int(math.Round(float64(grainDelta(x, y)) * amount))
			if a == 255 {
				img.Pix[i] = u8(float64(int(img.Pix[i]) + d))
				img.Pix[i+1] = u8(float64(int(img.Pix[i+1]) + d))
				img.Pix[i+2] = u8(float64(int(img.Pix[i+2]) + d))
				continue
			}
			r, g, bl := straightRGB(img.Pix[i], img.Pix[i+1], img.Pix[i+2], a)
			writePremul(img, i, u8(float64(int(r)+d)), u8(float64(int(g)+d)), u8(float64(int(bl)+d)), a)
		}
	}
}

func grainDelta(x, y int) int {
	n := uint32(x)*1664525 + uint32(y)*1013904223
	n ^= n >> 16
	return int(n%25) - 12
}

func applyTemplateBorder(img *image.RGBA, b thumbtmpl.Border, theme thumbtmpl.Theme) error {
	if b.Kind == "" || b.Kind == thumbtmpl.BorderNone || b.Width <= 0 {
		return nil
	}
	px := int(math.Round(thumbtmpl.LengthPx(b.Width, img.Bounds().Dy())))
	if px < 1 {
		px = 1
	}
	defaultColor := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	if b.Kind == thumbtmpl.BorderPolaroid {
		defaultColor = color.NRGBA{R: 244, G: 241, B: 234, A: 255}
	}
	c, err := resolveNRGBA(b.Color, theme, defaultColor)
	if err != nil {
		return fmt.Errorf("border: %w", err)
	}
	c.A = 255
	switch b.Kind {
	case thumbtmpl.BorderSolid:
		paintBorder(img, img.Bounds(), px, c)
	case thumbtmpl.BorderFrame:
		paintFrameBorder(img, px, c)
	case thumbtmpl.BorderPolaroid:
		paintPolaroid(img, px, c)
	default:
		return fmt.Errorf("border %q is unknown", b.Kind)
	}
	return nil
}

func paintFrameBorder(img *image.RGBA, px int, c color.NRGBA) {
	if px < 2 {
		paintBorder(img, img.Bounds(), px, c)
		return
	}
	outer := px / 2
	if outer < 1 {
		outer = 1
	}
	paintBorder(img, img.Bounds(), outer, c)
	inner := color.NRGBA{R: c.R / 4, G: c.G / 4, B: c.B / 4, A: 255}
	inset := img.Bounds().Inset(outer)
	if inset.Empty() {
		return
	}
	paintBorder(img, inset, px-outer, inner)
}

func paintPolaroid(img *image.RGBA, side int, c color.NRGBA) {
	b := img.Bounds()
	if side < 1 || b.Empty() {
		return
	}
	bottom := side * 3
	if bottom > b.Dy()/2 {
		bottom = b.Dy() / 2
	}
	if bottom < side {
		bottom = side
	}
	uniform := image.NewUniform(c)
	// Top, left, and right stay at Width. The bottom lip is three times that.
	drawRows(img, b.Min.X, b.Min.Y, b.Max.X, min(b.Min.Y+side, b.Max.Y), uniform)
	drawRows(img, b.Min.X, max(b.Min.Y, b.Max.Y-bottom), b.Max.X, b.Max.Y, uniform)
	drawRows(img, b.Min.X, b.Min.Y, min(b.Min.X+side, b.Max.X), b.Max.Y, uniform)
	drawRows(img, max(b.Min.X, b.Max.X-side), b.Min.Y, b.Max.X, b.Max.Y, uniform)
}

func drawRows(img *image.RGBA, x0, y0, x1, y1 int, src image.Image) {
	if x1 <= x0 || y1 <= y0 {
		return
	}
	r := image.Rect(x0, y0, x1, y1).Intersect(img.Bounds())
	if r.Empty() {
		return
	}
	drawOver(img, r, src)
}

func drawOver(img *image.RGBA, r image.Rectangle, src image.Image) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			sr, sg, sb, sa := src.At(x, y).RGBA()
			if sa == 0 {
				continue
			}
			i := img.PixOffset(x, y)
			if sa == 0xffff {
				img.Pix[i] = uint8(sr >> 8)
				img.Pix[i+1] = uint8(sg >> 8)
				img.Pix[i+2] = uint8(sb >> 8)
				img.Pix[i+3] = 255
				continue
			}
			a := uint32(sa >> 8)
			inv := 255 - a
			img.Pix[i] = uint8((sr>>8)*a/255 + uint32(img.Pix[i])*inv/255)
			img.Pix[i+1] = uint8((sg>>8)*a/255 + uint32(img.Pix[i+1])*inv/255)
			img.Pix[i+2] = uint8((sb>>8)*a/255 + uint32(img.Pix[i+2])*inv/255)
			img.Pix[i+3] = uint8(a + uint32(img.Pix[i+3])*inv/255)
		}
	}
}

func straightRGB(r, g, b, a uint8) (uint8, uint8, uint8) {
	if a == 255 || a == 0 {
		return r, g, b
	}
	return uint8(uint32(r) * 255 / uint32(a)), uint8(uint32(g) * 255 / uint32(a)), uint8(uint32(b) * 255 / uint32(a))
}

func writePremul(img *image.RGBA, i int, r, g, b, a uint8) {
	if a == 255 {
		img.Pix[i] = r
		img.Pix[i+1] = g
		img.Pix[i+2] = b
		img.Pix[i+3] = 255
		return
	}
	img.Pix[i] = uint8(uint32(r) * uint32(a) / 255)
	img.Pix[i+1] = uint8(uint32(g) * uint32(a) / 255)
	img.Pix[i+2] = uint8(uint32(b) * uint32(a) / 255)
	img.Pix[i+3] = a
}

func lerp(a, b, t float64) float64 {
	return a + (b-a)*t
}

func u8(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v + 0.5)
}
