package thumbs

import (
	"errors"
	"image"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

// CutoutOrBox returns the cutout when it keeps an opaque pixel.
// A nil cutout, a cutout error, or a fully transparent result returns src
// and fallback "box". A nil src returns an error.
func CutoutOrBox(src image.Image, cutout func(image.Image) (image.Image, error)) (image.Image, string, error) {
	if src == nil {
		return nil, "", errors.New("nil source image")
	}
	if cutout == nil {
		return src, thumbtmpl.CutoutModeBox, nil
	}
	out, err := cutout(src)
	if err != nil || !hasOpaquePixel(out) {
		return src, thumbtmpl.CutoutModeBox, nil
	}
	return out, "", nil
}

func hasOpaquePixel(img image.Image) bool {
	if img == nil {
		return false
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a > 0 {
				return true
			}
		}
	}
	return false
}
