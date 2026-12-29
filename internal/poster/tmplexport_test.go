package poster

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

func TestEncodeUploadNoisyLandscape(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for y := 0; y < 1080; y++ {
		for x := 0; x < 1920; x++ {
			n := uint32(x*13 + y*29)
			n ^= n << 7
			i := img.PixOffset(x, y)
			img.Pix[i] = uint8(30 + (x * 160 / 1920) + int(n%23))
			img.Pix[i+1] = uint8(20 + (y * 140 / 1080) + int((n>>8)%19))
			img.Pix[i+2] = uint8(70 + int(n%31))
			img.Pix[i+3] = 255
		}
	}
	data, err := EncodeUpload(img, thumbtmpl.Aspect16x9)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) >= thumbtmpl.MaxUploadBytes {
		t.Fatalf("jpeg is %d bytes", len(data))
	}
	if len(data) < 3 || data[0] != 0xff || data[1] != 0xd8 {
		t.Fatal("result is not a jpeg")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width < 1280 || cfg.Height < 720 {
		t.Fatalf("jpeg %dx%d is below the landscape floor", cfg.Width, cfg.Height)
	}
}

func TestEncodeUploadRejectsUnknownAspect(t *testing.T) {
	if _, err := EncodeUpload(solid(16, 16, color.RGBA{R: 255, A: 255}), "nope"); err == nil {
		t.Fatal("unknown aspect was accepted")
	}
	if _, err := EncodeUpload(nil, thumbtmpl.Aspect16x9); err == nil {
		t.Fatal("nil image was accepted")
	}
}
