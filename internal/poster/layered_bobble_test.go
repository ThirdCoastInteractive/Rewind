package poster

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"strings"
	"testing"
)

func solidFrame(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestBobbleHeadScalePlantsChinAndCutsEllipse(t *testing.T) {
	const w, h = 400, 400
	fitted := solidFrame(w, h, color.RGBA{255, 255, 255, 255})
	face := Face{X: 100, Y: 100, W: 200, H: 200} // chin at (200, 300)
	fitted.SetRGBA(200, 180, color.RGBA{255, 0, 0, 255})
	fitted.SetRGBA(200, 240, color.RGBA{255, 255, 255, 255})
	fitted.SetRGBA(200, 300, color.RGBA{0, 0, 255, 255})
	fitted.SetRGBA(250, 240, color.RGBA{0, 255, 0, 255})

	canvas := image.Rect(0, 0, w, h)
	out := renderFrameCutout(canvas, fitted, canvas, &face, nil, Layer{Mask: "face", HeadScale: 2})

	chin := out.RGBAAt(200, 300)
	if chin.R != 0 || chin.G != 0 || chin.B != 255 || chin.A != 255 {
		t.Fatalf("chin moved or was cut: %+v", chin)
	}
	// (200, 180) is 120px above the chin. Scale 2 plants it 240px above, at y=60.
	moved := out.RGBAAt(200, 60)
	if moved.R != 255 || moved.G != 0 || moved.B != 0 || moved.A != 255 {
		t.Fatalf("head pixel did not double away from the chin: %+v", moved)
	}
	leftBehind := out.RGBAAt(200, 180)
	if leftBehind.R != 255 || leftBehind.G != 255 || leftBehind.B != 255 || leftBehind.A != 255 {
		t.Fatalf("source head pixel should be replaced by the scaled sample, got %+v", leftBehind)
	}
	// (250, 240) is (50, -60) from the chin and lands at (300, 180).
	side := out.RGBAAt(300, 180)
	if side.R != 0 || side.G != 255 || side.B != 0 || side.A != 255 {
		t.Fatalf("side head pixel did not double: %+v", side)
	}
	for _, p := range []image.Point{{0, 0}, {399, 0}, {0, 399}, {399, 399}, {200, 399}} {
		c := out.RGBAAt(p.X, p.Y)
		if c.A != 0 {
			t.Fatalf("pixel %v outside the face ellipse is not transparent: %+v", p, c)
		}
	}
}

func TestBobbleHeadExtendsOutsideLayerBox(t *testing.T) {
	fitted := solidFrame(400, 350, color.RGBA{255, 255, 255, 255})
	// Box starts at y=50. Canvas (200, 160) is local (200, 110), 120px above chin y=280.
	fitted.SetRGBA(200, 110, color.RGBA{255, 0, 0, 255})
	face := Face{X: 100, Y: 80, W: 200, H: 200}
	box := image.Rect(0, 50, 400, 400)
	out := renderFrameCutout(image.Rect(0, 0, 400, 400), fitted, box, &face, nil, Layer{Mask: "face", HeadScale: 2})
	got := out.RGBAAt(200, 40)
	if got.R != 255 || got.G != 0 || got.B != 0 || got.A != 255 {
		t.Fatalf("scaled head should leave the layer box and stay on the canvas, got %+v", got)
	}
}

func TestJawFeatherIsSoftBelowTheChin(t *testing.T) {
	fitted := solidFrame(400, 400, color.RGBA{255, 0, 0, 255})
	face := Face{X: 100, Y: 100, W: 200, H: 200}
	out := renderFrameCutout(image.Rect(0, 0, 400, 400), fitted, image.Rect(0, 0, 400, 400), &face, nil, Layer{Mask: "face"})
	inside := out.RGBAAt(200, 290)
	if inside.A != 255 {
		t.Fatalf("inside the ellipse should be opaque, alpha %d", inside.A)
	}
	jaw := out.RGBAAt(200, 306)
	if jaw.A < 100 || jaw.A > 160 {
		t.Fatalf("jaw feather at 6px should be about half coverage, alpha %d", jaw.A)
	}
	if out.RGBAAt(200, 330).A != 0 {
		t.Fatalf("past the 12px jaw feather should be transparent, alpha %d", out.RGBAAt(200, 330).A)
	}
	if out.RGBAAt(200, 90).A != 0 {
		t.Fatalf("top of the ellipse should stay a hard cut, alpha %d", out.RGBAAt(200, 90).A)
	}
}

func TestStickerAddsOpaqueOutline(t *testing.T) {
	fitted := solidFrame(400, 400, color.RGBA{255, 0, 0, 255})
	face := Face{X: 100, Y: 100, W: 200, H: 200}
	out := renderFrameCutout(image.Rect(0, 0, 400, 400), fitted, image.Rect(0, 0, 400, 400), &face, nil, Layer{Mask: "face", Pop: "sticker"})
	center := out.RGBAAt(200, 200)
	if center.R < 240 || center.G > 20 || center.B > 20 || center.A < 250 {
		t.Fatalf("sticker covered the photo: %+v", center)
	}
	if out.RGBAAt(0, 0).A != 0 {
		t.Fatalf("sticker filled the canvas, corner alpha %d", out.RGBAAt(0, 0).A)
	}
	white, black := 0, 0
	for y := 0; y < 400; y++ {
		for x := 0; x < 400; x++ {
			c := out.RGBAAt(x, y)
			if c.A < 240 {
				continue
			}
			if c.R >= 240 && c.G >= 240 && c.B >= 240 {
				white++
				dist := ellipseSignedDist(float64(x), float64(y), 200, 200, 100, 100)
				if dist < -20 || dist > 36 {
					t.Fatalf("white outline pixel (%d,%d) is not on the edge, dist %.1f", x, y, dist)
				}
			}
			if c.R < 20 && c.G < 20 && c.B < 20 {
				black++
			}
		}
	}
	if white < 100 {
		t.Fatalf("sticker outline has %d opaque white pixels", white)
	}
	if black < 30 {
		t.Fatalf("sticker shadow has %d opaque black pixels", black)
	}
}

func TestFloatKeepsHeadForcesScaleAndStrokes(t *testing.T) {
	fitted := solidFrame(400, 400, color.RGBA{255, 255, 255, 255})
	face := Face{X: 150, Y: 150, W: 100, H: 100} // chin (200, 250)
	fitted.SetRGBA(200, 180, color.RGBA{255, 0, 0, 255})
	fitted.SetRGBA(200, 250, color.RGBA{0, 0, 255, 255})
	fitted.SetRGBA(200, 320, color.RGBA{0, 255, 0, 255})
	out := renderFrameCutout(image.Rect(0, 0, 400, 400), fitted, image.Rect(0, 0, 400, 400), &face, nil, Layer{Pop: "float"})
	moved := out.RGBAAt(200, 110)
	if moved.R != 255 || moved.G != 0 || moved.B != 0 || moved.A != 255 {
		t.Fatalf("float should force head_scale 2, got %+v at doubled point", moved)
	}
	chin := out.RGBAAt(200, 250)
	if chin.R != 0 || chin.G != 0 || chin.B != 255 || chin.A != 255 {
		t.Fatalf("float chin moved: %+v", chin)
	}
	body := out.RGBAAt(200, 320)
	if body.A != 0 {
		t.Fatalf("float kept the body: %+v", body)
	}
	stroke := out.RGBAAt(200, 40)
	if stroke.R != 255 || stroke.G != 255 || stroke.B != 255 || stroke.A != 255 {
		t.Fatalf("float sticker stroke missing at the head edge: %+v", stroke)
	}
}

func TestBodyScaleShrinksAboutTheChin(t *testing.T) {
	fitted := solidFrame(400, 400, color.RGBA{255, 255, 255, 255})
	face := Face{X: 100, Y: 100, W: 200, H: 200} // chin (200, 300)
	fitted.SetRGBA(200, 360, color.RGBA{0, 255, 0, 255})
	out := renderFrameCutout(image.Rect(0, 0, 400, 400), fitted, image.Rect(0, 0, 400, 400), &face, nil, Layer{BodyScale: 0.8})
	got := out.RGBAAt(200, 348)
	if got.R != 0 || got.G != 255 || got.B != 0 || got.A != 255 {
		t.Fatalf("body pixel did not scale toward the chin: %+v", got)
	}
}

func TestSubjectMaskUsesAlphaNotTheFaceEllipse(t *testing.T) {
	fitted := solidFrame(80, 80, color.RGBA{255, 0, 0, 255})
	subject := image.NewRGBA(image.Rect(0, 0, 80, 80))
	for y := 10; y < 30; y++ {
		for x := 10; x < 30; x++ {
			subject.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
		}
	}
	box := image.Rect(0, 0, 80, 80)
	face := Face{X: 20, Y: 20, W: 40, H: 40}
	out := renderFrameCutout(box, fitted, box, &face, subject, Layer{Mask: "subject"})
	kept := out.RGBAAt(20, 20)
	if kept.R != 255 || kept.A != 255 {
		t.Fatalf("subject alpha did not keep the photo: %+v", kept)
	}
	// (40, 40) is inside the face ellipse and outside the subject rect.
	if out.RGBAAt(40, 40).A != 0 {
		t.Fatalf("subject mask fell back to the face ellipse, alpha %d", out.RGBAAt(40, 40).A)
	}
}

func TestBobbleSpecValidation(t *testing.T) {
	base := func() Spec {
		return Spec{Size: []int{1280, 720}, Layers: []Layer{{Type: "frame", Box: []float64{0, 0, 10, 10}}}}
	}
	reject := func(name string, mutate func(*Spec), want string) {
		t.Helper()
		s := base()
		mutate(&s)
		err := ValidateSpec(s)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
	reject("mask", func(s *Spec) { s.Layers[0].Mask = "blur" }, "unknown mask")
	reject("pop", func(s *Spec) { s.Layers[0].Pop = "glow" }, "unknown pop")
	reject("head low", func(s *Spec) { s.Layers[0].HeadScale = 1.1 }, "head_scale")
	reject("head high", func(s *Spec) { s.Layers[0].HeadScale = 2.5 }, "head_scale")
	reject("body", func(s *Spec) { s.Layers[0].BodyScale = 0.5 }, "body_scale")
	reject("nan", func(s *Spec) { s.Layers[0].HeadScale = math.NaN() }, "non-finite")
	reject("inf", func(s *Spec) { s.Layers[0].BodyScale = math.Inf(1) }, "non-finite")
	reject("face index", func(s *Spec) {
		n := -1
		s.Layers[0].FaceIndex = &n
	}, "face_index")
	reject("rotate", func(s *Spec) {
		s.Layers[0].Pop = "sticker"
		s.Layers[0].Rotate = 9
	}, "rotate")

	ok := base()
	ok.Layers[0].Mask = "face"
	ok.Layers[0].HeadScale = 2
	ok.Layers[0].BodyScale = 0.6
	ok.Layers[0].Pop = "sticker"
	if err := ValidateSpec(ok); err != nil {
		t.Fatal(err)
	}
	off := base()
	off.Layers[0].HeadScale = 1
	off.Layers[0].BodyScale = 1
	off.Layers[0].Pop = "shout"
	if err := ValidateSpec(off); err != nil {
		t.Fatal(err)
	}
}

func TestSpecStillRejectsBlurAndFourthFrame(t *testing.T) {
	blur := Spec{Size: []int{1280, 720}, Layers: []Layer{{Type: "bgblur"}}}
	if err := ValidateSpec(blur); err == nil || !strings.Contains(err.Error(), "blur is not allowed") {
		t.Fatalf("expected blur rejection, got %v", err)
	}
	fourth := Spec{Size: []int{1280, 720}, Layers: []Layer{
		{Type: "frame", Box: []float64{0, 0, 1, 1}},
		{Type: "frame", Box: []float64{0, 0, 1, 1}},
		{Type: "frame", Box: []float64{0, 0, 1, 1}},
		{Type: "frame", Box: []float64{0, 0, 1, 1}},
	}}
	if err := ValidateSpec(fourth); err == nil || !strings.Contains(err.Error(), "at most 3 frame") {
		t.Fatalf("fourth frame was accepted: %v", err)
	}
}

type subjectErrProvider struct{ img image.Image }

func (p subjectErrProvider) Grab(context.Context, string, float64, int) (image.Image, error) {
	return p.img, nil
}
func (p subjectErrProvider) SubjectMask(context.Context, string, float64) (image.Image, error) {
	return nil, errors.New("detector down")
}

func TestSubjectMaskWithoutProviderErrors(t *testing.T) {
	img := solidFrame(32, 18, color.RGBA{200, 20, 20, 255})
	s := Spec{Size: []int{1280, 720}, Layers: []Layer{{
		Type: "frame", Video: "v", Box: []float64{0, 0, 1280, 720}, Mask: "subject",
	}}}
	_, err := RenderSpec(context.Background(), s, testFrames{img: img}, false)
	if err == nil || !strings.Contains(err.Error(), "subject mask") {
		t.Fatalf("missing provider: %v", err)
	}
	_, err = RenderSpec(context.Background(), s, subjectErrProvider{img: img}, false)
	if err == nil || !strings.Contains(err.Error(), "subject mask") {
		t.Fatalf("provider error: %v", err)
	}
}

type faceMaskProvider struct {
	img   image.Image
	mask  image.Image
	faces []Face
}

func (p faceMaskProvider) Grab(context.Context, string, float64, int) (image.Image, error) {
	return p.img, nil
}
func (p faceMaskProvider) Faces(context.Context, string, float64) ([]Face, error) {
	return p.faces, nil
}
func (p faceMaskProvider) SubjectMask(context.Context, string, float64) (image.Image, error) {
	return p.mask, nil
}

func TestRenderSpecFaceMaskLeavesCornerTransparent(t *testing.T) {
	img := solidFrame(32, 18, color.RGBA{220, 10, 10, 255})
	s := Spec{Size: []int{1280, 720}, Layers: []Layer{{
		Type: "frame", Video: "v", Box: []float64{0, 0, 1280, 720},
		Mask: "face", HeadScale: 2,
	}}}
	r, err := RenderSpec(context.Background(), s, faceMaskProvider{
		img: img, faces: []Face{{X: 760, Y: 290, W: 400, H: 400}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(r.JPEG))
	if err != nil {
		t.Fatal(err)
	}
	corner := color.RGBAModel.Convert(decoded.At(0, 0)).(color.RGBA)
	if corner.R > 40 || corner.G > 40 || corner.B > 40 {
		t.Fatalf("corner outside the ellipse should show the empty canvas, got %+v", corner)
	}
	mid := color.RGBAModel.Convert(decoded.At(640, 300)).(color.RGBA)
	if mid.R < 150 || mid.G > 80 {
		t.Fatalf("scaled head should keep the photo color, got %+v", mid)
	}
}

func TestFaceMaskUsesTheVisibleFace(t *testing.T) {
	img := solidFrame(32, 18, color.RGBA{220, 10, 10, 255})
	s := Spec{Size: []int{1280, 720}, Layers: []Layer{
		{Type: "bar", Box: []float64{0, 0, 640, 720}, Color: "#FFD400"},
		{Type: "frame", Video: "v", Box: []float64{0, 0, 640, 720}, Mask: "face", Focus: []float64{0.5, 0.4}},
	}}
	outside := Face{X: 1700, Y: 100, W: 200, H: 800}
	inside := Face{X: 800, Y: 300, W: 300, H: 300}
	r, err := RenderSpec(context.Background(), s, faceMaskProvider{img: img, faces: []Face{outside, inside}}, false)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(r.JPEG))
	if err != nil {
		t.Fatal(err)
	}
	facePx := color.RGBAModel.Convert(decoded.At(313, 300)).(color.RGBA)
	if facePx.R < 150 || facePx.G > 80 {
		t.Fatalf("visible face should paint over the bar, got %+v", facePx)
	}
	corner := color.RGBAModel.Convert(decoded.At(8, 8)).(color.RGBA)
	if corner.R < 200 || corner.G < 150 || corner.B > 40 {
		t.Fatalf("panel corner outside the ellipse should keep the bar, got %+v", corner)
	}
	_, err = RenderSpec(context.Background(), s, faceMaskProvider{img: img, faces: []Face{outside}}, false)
	if err == nil || !strings.Contains(err.Error(), "face is outside the frame") {
		t.Fatalf("cropped-out face: %v", err)
	}
}

func TestSelectLayerFaceUsesIndexOrLargest(t *testing.T) {
	faces := []Face{{X: 0, Y: 0, W: 10, H: 10}, {X: 1, Y: 1, W: 30, H: 30}}
	got, err := selectLayerFace(faces, nil)
	if err != nil || got != faces[1] {
		t.Fatalf("largest face %+v %v", got, err)
	}
	idx := 0
	got, err = selectLayerFace(faces, &idx)
	if err != nil || got != faces[0] {
		t.Fatalf("indexed face %+v %v", got, err)
	}
}
