package frames

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"math"
)

// CropJPEG cuts a normalized rectangle out of a JPEG and re-encodes it.
// The rectangle is clamped to the frame. Crops under 8 pixels are rejected.
func CropJPEG(src []byte, x, y, w, h float64) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	fw, fh := b.Dx(), b.Dy()
	if fw < 2 || fh < 2 {
		return nil, fmt.Errorf("frame is too small")
	}
	x0 := b.Min.X + int(math.Round(x*float64(fw)))
	y0 := b.Min.Y + int(math.Round(y*float64(fh)))
	x1 := b.Min.X + int(math.Round((x+w)*float64(fw)))
	y1 := b.Min.Y + int(math.Round((y+h)*float64(fh)))
	rect := image.Rect(x0, y0, x1, y1).Intersect(b)
	if rect.Dx() < 8 || rect.Dy() < 8 {
		return nil, fmt.Errorf("crop is too small")
	}
	dst := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(dst, dst.Bounds(), img, rect.Min, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
