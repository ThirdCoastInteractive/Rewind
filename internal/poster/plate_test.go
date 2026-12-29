package poster

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

type idImages map[string]image.Image

func (m idImages) Open(_ context.Context, id string) (image.Image, error) {
	img := m[id]
	if img == nil {
		return nil, errString("missing " + id)
	}
	return img, nil
}

type errString string

func (e errString) Error() string { return string(e) }

func filledRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestOpaquePhotoPixelsMatchTheFittedSource(t *testing.T) {
	const w, h = 32, 18
	src := filledRGBA(w, h, color.RGBA{R: 200, G: 20, B: 20, A: 255})
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	layer := Layer{Type: "frame", Box: []float64{0, 0, float64(w), float64(h)}, Border: "#00ffff", BorderW: 2}
	if err := paintPhotographicFrame(context.Background(), canvas, src, canvas.Bounds(), layer, nil, src, nil, "", nil); err != nil {
		t.Fatal(err)
	}
	got := canvas.RGBAAt(w/2, h/2)
	if got.R != 200 || got.G != 20 || got.B != 20 || got.A != 255 {
		t.Fatalf("interior = %+v", got)
	}
}

func TestTransparentClipartLeavesThePlate(t *testing.T) {
	plate := filledRGBA(8, 8, color.RGBA{R: 10, G: 20, B: 200, A: 255})
	canvas := image.NewRGBA(plate.Bounds())
	paintPlate(canvas, plate)
	chip := filledRGBA(8, 8, color.RGBA{A: 0})
	chip.SetRGBA(7, 7, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	paintClipart(canvas, chip, Layer{Box: []float64{0, 0, 8, 8}})
	if got := canvas.RGBAAt(0, 0); got.R != 10 || got.G != 20 || got.B != 200 {
		t.Fatalf("transparent pixel changed the plate: %+v", got)
	}
	if got := canvas.RGBAAt(7, 7); got.R < 200 {
		t.Fatalf("opaque chip pixel = %+v", got)
	}
}

func TestPlateCompositeKeepsGeneratedColor(t *testing.T) {
	plate := filledRGBA(4, 4, color.RGBA{R: 40, G: 10, B: 180, A: 255})
	spec := Spec{
		Size:    []int{1280, 720},
		Library: idImages{"plate": plate},
		Layers:  []Layer{{Type: "plate", LibraryVersionID: "plate", Provenance: "generated"}},
	}
	res, err := RenderSpec(context.Background(), spec, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(res.JPEG))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(100, 100).RGBA()
	if r>>8 < 20 || b>>8 < 100 {
		t.Fatalf("plate jpeg pixel = %d %d %d", r>>8, g>>8, b>>8)
	}
}

func TestFeedPreviewSizes(t *testing.T) {
	spec := Spec{Size: []int{1280, 720}, Layers: []Layer{{Type: "bar", Box: []float64{0, 0, 1280, 720}, Color: "#224466"}}}
	wide, err := RenderSpecPreview(context.Background(), spec, nil, 320)
	if err != nil {
		t.Fatal(err)
	}
	if wide.Width != 320 || wide.Height != 180 {
		t.Fatalf("320 preview = %dx%d", wide.Width, wide.Height)
	}
	mobile, err := RenderSpecPreview(context.Background(), spec, nil, 168)
	if err != nil {
		t.Fatal(err)
	}
	if mobile.Width != 168 || mobile.Height != 94 {
		t.Fatalf("168 preview = %dx%d", mobile.Width, mobile.Height)
	}
	short := Spec{Size: []int{1080, 1920}, Layers: []Layer{{Type: "bar", Box: []float64{0, 0, 1080, 1920}, Color: "#224466"}}}
	portrait, err := RenderSpecPreview(context.Background(), short, nil, 94)
	if err != nil {
		t.Fatal(err)
	}
	if portrait.Width != 94 || portrait.Height != 167 {
		t.Fatalf("portrait preview = %dx%d", portrait.Width, portrait.Height)
	}
}

func TestInvisibleLayerIsNotPainted(t *testing.T) {
	off := false
	spec := Spec{Size: []int{1280, 720}, Layers: []Layer{{
		Type: "bar", Box: []float64{0, 0, 1280, 720}, Color: "#ffffff", Visible: &off,
	}}}
	res, err := RenderSpec(context.Background(), spec, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(res.JPEG))
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, _ := img.At(10, 10).RGBA()
	if r>>8 > 40 {
		t.Fatalf("hidden white bar painted %d", r>>8)
	}
}
