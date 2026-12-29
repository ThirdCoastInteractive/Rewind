package vision_api

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func TestCropFaceUsesSavedGeometryToDistinguishFaces(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			if x < 100 {
				frame.Set(x, y, color.RGBA{R: 230, G: 20, B: 20, A: 255})
			} else {
				frame.Set(x, y, color.RGBA{R: 20, G: 20, B: 230, A: 255})
			}
		}
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, frame, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		box     map[string]float64
		wantRed bool
	}{
		{"left face", map[string]float64{"x1": 40, "y1": 20, "x2": 160, "y2": 180}, true},
		{"right face", map[string]float64{"x1": 240, "y1": 20, "x2": 360, "y2": 180}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			box, err := json.Marshal(tc.box)
			if err != nil {
				t.Fatal(err)
			}
			crop, err := cropFace(box, 400, 200, encoded.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			got, _, err := image.Decode(bytes.NewReader(crop))
			if err != nil {
				t.Fatal(err)
			}
			center := got.At(got.Bounds().Dx()/2, got.Bounds().Dy()/2)
			r, _, b, _ := center.RGBA()
			if (r > b) != tc.wantRed {
				t.Fatalf("crop center RGB = %d/%d, want red=%v", r, b, tc.wantRed)
			}
		})
	}
}

func TestCropFaceRejectsMalformedAndOutOfBoundsBoxes(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 64, 64))
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, frame, nil); err != nil {
		t.Fatal(err)
	}
	for _, box := range []string{
		`{`,
		`{"x1":0,"y1":0,"x2":65,"y2":64}`,
		`{"x1":10,"y1":10,"x2":5,"y2":30}`,
	} {
		if _, err := cropFace([]byte(box), 64, 64, encoded.Bytes()); err == nil {
			t.Errorf("accepted invalid box %s", box)
		}
	}
}
