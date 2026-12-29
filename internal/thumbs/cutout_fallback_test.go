package thumbs

import (
	"errors"
	"image"
	"image/color"
	"testing"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

func TestCutoutOrBoxErrorFallsBack(t *testing.T) {
	src := thumbtmpl.SyntheticFrame(thumbtmpl.SynthOne, 64, 36)
	got, fallback, err := CutoutOrBox(src, func(image.Image) (image.Image, error) {
		return image.NewRGBA(image.Rect(0, 0, 4, 4)), errors.New("cutout failed")
	})
	if err != nil || fallback != thumbtmpl.CutoutModeBox || got != src {
		t.Fatalf("fallback image=%v %q err=%v", got == src, fallback, err)
	}
}

func TestCutoutOrBoxNilCutoutFallsBack(t *testing.T) {
	src := thumbtmpl.SyntheticFrame(thumbtmpl.SynthOne, 64, 36)
	got, fallback, err := CutoutOrBox(src, nil)
	if err != nil || fallback != thumbtmpl.CutoutModeBox || got != src {
		t.Fatalf("nil cutout = %v %q err=%v", got == src, fallback, err)
	}
}

func TestCutoutOrBoxNilSource(t *testing.T) {
	_, _, err := CutoutOrBox(nil, nil)
	if err == nil {
		t.Fatal("nil source returned no error")
	}
}

func TestCutoutOrBoxSyntheticFace(t *testing.T) {
	w, h := 320, 180
	src := thumbtmpl.SyntheticFrame(thumbtmpl.SynthOne, w, h)
	got, fallback, err := CutoutOrBox(src, keySyntheticBackground)
	if err != nil {
		t.Fatal(err)
	}
	if fallback != "" {
		t.Fatalf("fallback = %q", fallback)
	}
	if _, _, _, a := got.At(0, 0).RGBA(); a != 0 {
		t.Fatal("background stayed opaque")
	}
	cx, cy := int(float64(w)*0.55), int(float64(h)*0.42)
	if _, _, _, a := got.At(cx, cy).RGBA(); a == 0 {
		t.Fatal("face ellipse was removed")
	}
}

func TestCutoutOrBoxFullyTransparent(t *testing.T) {
	src := thumbtmpl.SyntheticFrame(thumbtmpl.SynthOne, 64, 36)
	got, fallback, err := CutoutOrBox(src, func(img image.Image) (image.Image, error) {
		return image.NewRGBA(img.Bounds()), nil
	})
	if err != nil || fallback != thumbtmpl.CutoutModeBox || got != src {
		t.Fatalf("transparent fallback image=%v %q err=%v", got == src, fallback, err)
	}
	r, g, b, a := got.At(0, 0).RGBA()
	if a == 0 || r>>8 != 0x20 || g>>8 != 0x40 || b>>8 != 0x60 {
		t.Fatalf("source pixel = %d %d %d %d", r, g, b, a)
	}
}

func keySyntheticBackground(src image.Image) (image.Image, error) {
	b := src.Bounds()
	out := image.NewNRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := src.At(x, y).RGBA()
			if r>>8 == 0x20 && g>>8 == 0x40 && bl>>8 == 0x60 {
				continue
			}
			out.SetNRGBA(x, y, color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(bl >> 8), A: uint8(a >> 8)})
		}
	}
	return out, nil
}
