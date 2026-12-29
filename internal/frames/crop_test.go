package frames

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func TestCropJPEGKeepsTheLeftHalf(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			c := color.RGBA{R: 255, A: 255}
			if x >= 20 {
				c = color.RGBA{B: 255, A: 255}
			}
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	raw, err := CropJPEG(buf.Bytes(), 0, 0, 0.5, 1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds().Dx() < 16 {
		t.Fatalf("width %d", got.Bounds().Dx())
	}
	r, _, b, _ := got.At(2, 2).RGBA()
	if r < 40000 || b > 20000 {
		t.Fatalf("left crop is not red: r=%d b=%d", r, b)
	}
}
