package poster

import (
	"image"
	"testing"
)

func TestNudgeShortSpecLiftsFaceIntoSafeZone(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	face := Face{X: 910, Y: 490, W: 100, H: 100}
	spec := Spec{Size: []int{1080, 1920}, Layers: []Layer{{
		Type: "frame", Fit: "contain", Box: []float64{0, 990, 1080, 930}, Video: "v",
	}}}
	before, ok := mapFaceToOutput(spec.Layers[0], face, src)
	if !ok {
		t.Fatal("face did not map")
	}
	if cy := before.Y + before.H/2; cy <= shortSafeBottom {
		t.Fatalf("fixture face center y = %v, want it below the safe zone", cy)
	}
	fixed, err := NudgeShortSpec(spec, [][]Face{{face}}, []image.Image{src})
	if err != nil {
		t.Fatal(err)
	}
	after, ok := mapFaceToOutput(fixed.Layers[0], face, src)
	if !ok {
		t.Fatal("nudged face did not map")
	}
	cy := after.Y + after.H/2
	if cy > shortSafeBottom || fixed.Layers[0].Box[1] >= spec.Layers[0].Box[1] {
		t.Fatalf("face center y=%v box=%v", cy, fixed.Layers[0].Box)
	}
	if zone := CheckSafeZone(fixed, []Face{after}); !zone.OK {
		t.Fatalf("nudged spec still fails: %v", zone.Problems)
	}
	again, err := NudgeShortSpec(fixed, [][]Face{{face}}, []image.Image{src})
	if err != nil {
		t.Fatal(err)
	}
	if again.Layers[0].Box[1] != fixed.Layers[0].Box[1] {
		t.Fatalf("second nudge moved the frame from %v to %v", fixed.Layers[0].Box, again.Layers[0].Box)
	}
}

func TestNudgeShortSpecLeavesAFittingFace(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	face := Face{X: 910, Y: 490, W: 100, H: 100}
	spec := Spec{Size: []int{1080, 1920}, Layers: []Layer{{
		Type: "frame", Fit: "contain", Box: []float64{0, 200, 1080, 900}, Video: "v",
	}}}
	fixed, err := NudgeShortSpec(spec, [][]Face{{face}}, []image.Image{src})
	if err != nil {
		t.Fatal(err)
	}
	if fixed.Layers[0].Box[0] != spec.Layers[0].Box[0] || fixed.Layers[0].Box[1] != spec.Layers[0].Box[1] {
		t.Fatalf("in-zone frame moved from %v to %v", spec.Layers[0].Box, fixed.Layers[0].Box)
	}
}

func TestNudgeShortSpecDoesNotShiftFacesThatCannotFit(t *testing.T) {
	faces := []Face{{X: 100, Y: 100, W: 80, H: 80}, {X: 100, Y: 1700, W: 80, H: 80}}
	spec := Spec{Size: []int{1080, 1920}, Layers: []Layer{{
		Type: "frame", Box: []float64{0, 0, 1080, 1920},
	}}}
	dx, dy, ok := faceTranslation(&spec, faces)
	if ok || dx != 0 || dy != 0 {
		t.Fatalf("span taller than the safe zone moved by %v,%v ok=%v", dx, dy, ok)
	}
}
