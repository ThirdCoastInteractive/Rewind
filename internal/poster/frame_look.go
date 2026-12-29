package poster

import (
	"image"
	"image/color"
	"image/draw"
	"math"
)

const (
	cardShadowDX = 12
	cardShadowDY = 10
	cardShadowA  = 112
)

// paintVignette darkens pixels toward the corners. Alpha is left unchanged.
func paintVignette(img *image.RGBA) {
	if img == nil {
		return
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
			// Flat through the middle, then a smooth falloff. Corners land well below 200 on white.
			t := 0.0
			if d > 0.45 {
				t = (d - 0.45) / 0.55
			}
			t = t * t * (3 - 2*t)
			shade := 1 - 0.70*t
			i := img.PixOffset(x, y)
			img.Pix[i] = scaleShade(img.Pix[i], shade)
			img.Pix[i+1] = scaleShade(img.Pix[i+1], shade)
			img.Pix[i+2] = scaleShade(img.Pix[i+2], shade)
		}
	}
}

func scaleShade(v uint8, shade float64) uint8 {
	x := float64(v) * shade
	if x <= 0 {
		return 0
	}
	if x >= 255 {
		return 255
	}
	return uint8(x + 0.5)
}

// paintCardShadow paints a hard translucent black card, shifted down-right and clipped to dst.
func paintCardShadow(dst *image.RGBA, box image.Rectangle) {
	if dst == nil || box.Empty() {
		return
	}
	shadow := box.Add(image.Pt(cardShadowDX, cardShadowDY)).Intersect(dst.Bounds())
	if shadow.Empty() {
		return
	}
	draw.Draw(dst, shadow, image.NewUniform(color.NRGBA{A: cardShadowA}), image.Point{}, draw.Over)
}

// placeStraightOrTilted draws fitted into box. A non-zero deg rotates about the box center.
func placeStraightOrTilted(dst *image.RGBA, fitted *image.RGBA, box image.Rectangle, deg float64) {
	if dst == nil || fitted == nil {
		return
	}
	if deg == 0 {
		draw.Draw(dst, box, fitted, fitted.Bounds().Min, draw.Over)
		return
	}
	layer := image.NewRGBA(dst.Bounds())
	draw.Draw(layer, box, fitted, fitted.Bounds().Min, draw.Over)
	rotated := rotateCutout(layer, box, deg)
	if rotated == nil {
		return
	}
	draw.Draw(dst, dst.Bounds(), rotated, rotated.Bounds().Min, draw.Over)
}
