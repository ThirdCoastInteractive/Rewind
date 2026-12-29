package poster

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"testing"
)

func TestPaintVignette(t *testing.T) {
	const n = 31
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.NRGBA{255, 255, 255, 255}), image.Point{}, draw.Src)
	paintVignette(img)

	center := img.RGBAAt(n/2, n/2)
	if center.R < 250 || center.G < 250 || center.B < 250 {
		t.Fatalf("center darkened: %+v", center)
	}
	if center.A != 255 {
		t.Fatalf("center alpha changed: %d", center.A)
	}
	corner := img.RGBAAt(0, 0)
	if corner.R >= 200 || corner.G >= 200 || corner.B >= 200 {
		t.Fatalf("corner not darkened: %+v", corner)
	}
	if corner.A != 255 {
		t.Fatalf("corner alpha changed: %d", corner.A)
	}
}

func TestPaintCardShadow(t *testing.T) {
	canvas := image.NewRGBA(image.Rect(0, 0, 80, 80))
	box := image.Rect(10, 10, 40, 40)
	paintCardShadow(canvas, box)

	// Shadow is the box shifted by +12 x and +10 y, so (46, 44) sits outside the source box.
	outside := image.Pt(46, 44)
	if outside.In(box) {
		t.Fatalf("probe %v is inside the source box", outside)
	}
	pix := canvas.RGBAAt(outside.X, outside.Y)
	if pix.A == 0 {
		t.Fatalf("shadow alpha outside the source box is zero: %+v", pix)
	}

	untouched := image.NewRGBA(canvas.Bounds())
	paintCardShadow(untouched, image.Rectangle{})
	if !bytes.Equal(untouched.Pix, image.NewRGBA(canvas.Bounds()).Pix) {
		t.Fatal("empty box painted a shadow")
	}
}

func TestPlaceStraightOrTilted(t *testing.T) {
	bounds := image.Rect(0, 0, 48, 48)
	box := image.Rect(10, 10, 38, 38)
	fitted := image.NewRGBA(image.Rect(0, 0, box.Dx(), box.Dy()))
	draw.Draw(fitted, fitted.Bounds(), image.NewUniform(color.NRGBA{R: 255, A: 255}), image.Point{}, draw.Src)

	straight := image.NewRGBA(bounds)
	placeStraightOrTilted(straight, fitted, box, 0)
	corner := image.Pt(box.Min.X, box.Min.Y)
	got := straight.RGBAAt(corner.X, corner.Y)
	want := color.RGBA{R: 255, A: 255}
	if got != want {
		t.Fatalf("deg 0 did not copy red into the box corner: %+v", got)
	}

	tilted := image.NewRGBA(bounds)
	placeStraightOrTilted(tilted, fitted, box, 20)
	moved := tilted.RGBAAt(corner.X, corner.Y)
	if moved == want {
		t.Fatalf("deg 20 left the box corner identical red: %+v", moved)
	}
}

func TestNonStickerCutoutTilt(t *testing.T) {
	bounds := image.Rect(0, 0, 48, 48)
	box := image.Rect(10, 10, 38, 38)
	fitted := image.NewRGBA(image.Rect(0, 0, box.Dx(), box.Dy()))
	draw.Draw(fitted, fitted.Bounds(), image.NewUniform(color.NRGBA{R: 220, G: 30, B: 10, A: 255}), image.Point{}, draw.Src)

	straight := renderFrameCutout(bounds, fitted, box, nil, nil, Layer{})
	placed := image.NewRGBA(bounds)
	draw.Draw(placed, box, fitted, fitted.Bounds().Min, draw.Over)
	if !bytes.Equal(straight.Pix, placed.Pix) {
		t.Fatal("rotate 0 non-sticker cutout was rotated")
	}

	tilted := renderFrameCutout(bounds, fitted, box, nil, nil, Layer{Rotate: 6})
	if bytes.Equal(straight.Pix, tilted.Pix) {
		t.Fatal("non-sticker cutout with rotate 6 matched rotate 0")
	}
}
