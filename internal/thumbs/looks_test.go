package thumbs

import (
	"math"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/poster"
)

func TestSetFrameGrade(t *testing.T) {
	spec := lookSpec()
	contrast := 1.15
	if err := SetFrameGrade(&spec, 0, nil, &contrast); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Sat != 0 || spec.Layers[0].Contrast != 1.15 {
		t.Fatalf("partial grade = %v %v", spec.Layers[0].Sat, spec.Layers[0].Contrast)
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}

	sat := 1.35
	if err := SetFrameGrade(&spec, 0, &sat, &contrast); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Sat != 1.35 || spec.Layers[0].Contrast != 1.15 {
		t.Fatalf("grade = %v %v", spec.Layers[0].Sat, spec.Layers[0].Contrast)
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}

	if err := SetFrameGrade(&spec, 0, nil, nil); err == nil || err.Error() != "sat or contrast is required" {
		t.Fatalf("missing grade: %v", err)
	}
	zero := 0.0
	if err := SetFrameGrade(&spec, 0, &zero, &contrast); err == nil {
		t.Fatal("expected sat 0 to fail")
	}
	if spec.Layers[0].Sat != 1.35 || spec.Layers[0].Contrast != 1.15 {
		t.Fatal("rejected grade changed the layer")
	}
	nan := math.NaN()
	if err := SetFrameGrade(&spec, 0, nil, &nan); err == nil {
		t.Fatal("expected NaN contrast to fail")
	}
	inf := math.Inf(1)
	if err := SetFrameGrade(&spec, 0, &inf, nil); err == nil {
		t.Fatal("expected Inf sat to fail")
	}
	requireTextLayer(t, func(spec *poster.Spec, index int) error {
		return SetFrameGrade(spec, index, &sat, &contrast)
	})
}

func TestSetFrameBorder(t *testing.T) {
	spec := lookSpec()
	if err := SetFrameBorder(&spec, 0, "accent", nil); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Border != "accent" || spec.Layers[0].BorderW != 10 {
		t.Fatalf("border = %q %v", spec.Layers[0].Border, spec.Layers[0].BorderW)
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}

	if err := SetFrameBorder(&spec, 0, "  ", nil); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Border != "accent" || spec.Layers[0].BorderW != 10 {
		t.Fatalf("default border = %q %v", spec.Layers[0].Border, spec.Layers[0].BorderW)
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}

	if err := SetFrameBorder(&spec, 0, "  #abc ", nil); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Border != "#abc" || spec.Layers[0].BorderW != 10 {
		t.Fatalf("hex border = %q %v", spec.Layers[0].Border, spec.Layers[0].BorderW)
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}
	if err := SetFrameBorder(&spec, 0, "a1b2c3", nil); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Border != "a1b2c3" {
		t.Fatalf("bare hex = %q", spec.Layers[0].Border)
	}

	zero := 0.0
	if err := SetFrameBorder(&spec, 0, "nope", &zero); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Border != "" || spec.Layers[0].BorderW != 0 {
		t.Fatalf("cleared border = %q %v", spec.Layers[0].Border, spec.Layers[0].BorderW)
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}

	wide := 41.0
	if err := SetFrameBorder(&spec, 0, "accent", &wide); err == nil {
		t.Fatal("expected border width above 40 to fail")
	}
	if spec.Layers[0].Border != "" || spec.Layers[0].BorderW != 0 {
		t.Fatal("rejected border changed the layer")
	}
	if err := SetFrameBorder(&spec, 0, "red", nil); err == nil {
		t.Fatal("expected a named colour to fail")
	}
	requireTextLayer(t, func(spec *poster.Spec, index int) error {
		return SetFrameBorder(spec, index, "accent", nil)
	})
}

func TestSetFrameVignette(t *testing.T) {
	spec := lookSpec()
	if err := SetFrameVignette(&spec, 0, true); err != nil {
		t.Fatal(err)
	}
	if !spec.Layers[0].Vignette {
		t.Fatal("vignette not set")
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}
	if err := SetFrameVignette(&spec, 0, false); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Vignette {
		t.Fatal("vignette still set")
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}
	requireTextLayer(t, func(spec *poster.Spec, index int) error {
		return SetFrameVignette(spec, index, true)
	})
}

func TestSetFrameShadow(t *testing.T) {
	spec := lookSpec()
	if err := SetFrameShadow(&spec, 0, true); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Shadow == nil || !*spec.Layers[0].Shadow {
		t.Fatal("shadow is not a true pointer")
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}
	if err := SetFrameShadow(&spec, 0, false); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Shadow != nil {
		t.Fatal("shadow was not cleared")
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}
	requireTextLayer(t, func(spec *poster.Spec, index int) error {
		return SetFrameShadow(spec, index, true)
	})
}

func TestSetFrameTilt(t *testing.T) {
	spec := lookSpec()
	if err := SetFrameTilt(&spec, 0, -4); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Rotate != -4 {
		t.Fatalf("rotate = %v", spec.Layers[0].Rotate)
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}
	if err := SetFrameTilt(&spec, 0, 9); err == nil {
		t.Fatal("expected tilt 9 to fail")
	}
	if spec.Layers[0].Rotate != -4 {
		t.Fatal("rejected tilt changed the layer")
	}
	if err := SetFrameTilt(&spec, 0, math.NaN()); err == nil {
		t.Fatal("expected NaN tilt to fail")
	}
	if err := SetFrameTilt(&spec, 0, 0); err != nil {
		t.Fatal(err)
	}
	if spec.Layers[0].Rotate != 0 {
		t.Fatalf("cleared rotate = %v", spec.Layers[0].Rotate)
	}
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}
	requireTextLayer(t, func(spec *poster.Spec, index int) error {
		return SetFrameTilt(spec, index, -4)
	})
}

func lookSpec() poster.Spec {
	return poster.Spec{
		Size: []int{1280, 720},
		Layers: []poster.Layer{{
			Type:  "frame",
			Video: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
			T:     1,
			Box:   []float64{0, 0, 640, 720},
		}},
	}
}

func requireTextLayer(t *testing.T, edit func(*poster.Spec, int) error) {
	t.Helper()
	spec := lookSpec()
	word := "NO"
	spec.Layers = append(spec.Layers, poster.Layer{
		Type:  "text",
		Words: []poster.Word{{&word, nil}},
		XY:    []float64{10, 10},
	})
	if err := poster.ValidateSpec(spec); err != nil {
		t.Fatal(err)
	}
	err := edit(&spec, 1)
	if err == nil || !strings.Contains(err.Error(), "not a frame") {
		t.Fatalf("text layer: %v", err)
	}
}
