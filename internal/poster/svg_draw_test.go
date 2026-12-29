package poster

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"strconv"
	"testing"
)

const blueSquareSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10" viewBox="0 0 10 10"><rect width="10" height="10" fill="#0000ff"/></svg>`

func TestValidateSVGSticker(t *testing.T) {
	spec := Spec{Size: []int{1280, 720}}
	for i := 1; i <= 8; i++ {
		spec.Layers = append(spec.Layers, svgLayer(strconv.Itoa(i), 0))
	}
	if err := ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}
	spec.Layers = append(spec.Layers, svgLayer("9", 0))
	if err := ValidateSpec(spec); err == nil {
		t.Fatal("ninth svg accepted")
	}
	bad := Spec{Size: []int{1280, 720}, Layers: []Layer{svgLayer("12a", 0)}}
	if err := ValidateSpec(bad); err == nil {
		t.Fatal("non-digit id accepted")
	}
	tilt := Spec{Size: []int{1280, 720}, Layers: []Layer{svgLayer("75119", 9)}}
	if err := ValidateSpec(tilt); err == nil {
		t.Fatal("rotate 9 accepted")
	}
	other := Spec{Size: []int{1280, 720}, Layers: []Layer{{Type: "svg", SVGSource: "openclipart", SVGID: "1", Box: []float64{0, 0, 10, 10}}}}
	if err := ValidateSpec(other); err == nil {
		t.Fatal("other library accepted")
	}
	upright := Spec{Size: []int{1280, 720}, Layers: []Layer{svgLayer("75119", 0)}}
	if err := ValidateSpec(upright); err != nil {
		t.Fatal(err)
	}
}

func TestRasterizeSVGPaintsBox(t *testing.T) {
	img, err := RasterizeSVG([]byte(blueSquareSVG), 16, 16)
	if err != nil {
		t.Fatal(err)
	}
	c := img.RGBAAt(8, 8)
	if c.B < 200 || c.R > 40 || c.A < 200 {
		t.Fatalf("center pixel %+v", c)
	}
}

func TestSVGRotateZeroStaysUpright(t *testing.T) {
	fitted, err := RasterizeSVG([]byte(blueSquareSVG), 40, 40)
	if err != nil {
		t.Fatal(err)
	}
	box := image.Rect(20, 20, 60, 60)
	up := image.NewRGBA(image.Rect(0, 0, 80, 80))
	tilt := image.NewRGBA(image.Rect(0, 0, 80, 80))
	placeStraightOrTilted(up, fitted, box, 0)
	placeStraightOrTilted(tilt, fitted, box, -4)
	if up.RGBAAt(20, 20).B < 200 {
		t.Fatalf("upright corner %+v", up.RGBAAt(20, 20))
	}
	if bytes.Equal(up.Pix, tilt.Pix) {
		t.Fatal("rotate 0 painted the same pixels as rotate -4")
	}
	reader := memSVG{body: []byte(blueSquareSVG)}
	plain := renderSticker(t, reader, 0)
	turned := renderSticker(t, reader, -4)
	if bytes.Equal(plain.JPEG, turned.JPEG) {
		t.Fatal("rendered rotate 0 matched rotate -4")
	}
	decoded, err := jpeg.Decode(bytes.NewReader(plain.JPEG))
	if err != nil {
		t.Fatal(err)
	}
	center := decoded.At(40, 40)
	r, g, b, _ := center.RGBA()
	if b>>8 < 150 || r>>8 > 80 {
		t.Fatalf("jpeg center r=%d g=%d b=%d", r>>8, g>>8, b>>8)
	}
}

type memSVG struct{ body []byte }

func (m memSVG) ReadSVG(context.Context, string, string) ([]byte, error) { return m.body, nil }

func renderSticker(t *testing.T, reader SVGReader, rotate float64) RenderResult {
	t.Helper()
	spec := Spec{Size: []int{1280, 720}, Layers: []Layer{svgLayer("75119", rotate)}, SVGs: reader}
	out, err := RenderSpec(context.Background(), spec, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func svgLayer(id string, rotate float64) Layer {
	return Layer{Type: "svg", SVGSource: "freesvg", SVGID: id, Box: []float64{20, 20, 40, 40}, Rotate: rotate}
}
