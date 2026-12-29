package poster

import (
	"strings"
	"testing"
)

func TestPickCutsHighestLumaChange(t *testing.T) {
	luma := []float64{10, 10, 10, 80, 82, 10}
	scores := NeighborLumaChange(luma)
	if scores[0] != 0 || scores[3] != 70 || scores[4] != 2 || scores[5] != 72 {
		t.Fatalf("scores %v", scores)
	}
	if got := PickCuts(luma, 3); !sameInts(got, []int{3, 4, 5}) {
		t.Fatalf("top 3 %v", got)
	}
	if got := PickCuts(luma, 2); !sameInts(got, []int{3, 5}) {
		t.Fatalf("top 2 %v", got)
	}
}

func TestNoFaceBoxIsPartialCenterSquare(t *testing.T) {
	got := LabelReaction([]float64{1.5, 4}, "person-1", nil, 1920, 1080)
	if !got.Partial || !strings.Contains(got.Note, "no face box is stored") {
		t.Fatalf("%+v", got)
	}
	if len(got.Frames) != 2 || !got.Frames[0].Partial || got.Frames[0].Crop == nil {
		t.Fatalf("%+v", got.Frames)
	}
	c := got.Frames[0].Crop
	if c.W != 1080 || c.H != 1080 || c.X != 420 || c.Y != 0 {
		t.Fatalf("center square %+v", c)
	}
	plain := LabelReaction([]float64{1}, "", nil, 1920, 1080)
	if plain.Partial || plain.Note != "" || plain.Frames[0].Crop != nil {
		t.Fatalf("no person %+v", plain)
	}
	box := Crop{X: 4, Y: 5, W: 6, H: 7}
	known := LabelReaction([]float64{2}, "person-1", &box, 100, 100)
	if known.Partial || known.Note != "" || known.Frames[0].Crop == nil || *known.Frames[0].Crop != box {
		t.Fatalf("stored box %+v", known)
	}
}

func TestParseFaceBox(t *testing.T) {
	px, ok := ParseFaceBox([]byte(`{"x1":10,"y1":20,"x2":40,"y2":80}`), 100, 100)
	if !ok || px != (Crop{X: 10, Y: 20, W: 30, H: 60}) {
		t.Fatalf("pixels %+v ok=%v", px, ok)
	}
	norm, ok := ParseFaceBox([]byte(`{"x1":0.1,"y1":0.2,"x2":0.5,"y2":0.6}`), 200, 100)
	if !ok || norm != (Crop{X: 20, Y: 20, W: 80, H: 40}) {
		t.Fatalf("normalized %+v ok=%v", norm, ok)
	}
	if _, ok := ParseFaceBox([]byte(`{}`), 10, 10); ok {
		t.Fatal("empty box parsed")
	}
}

func TestCenterSquare(t *testing.T) {
	if got := CenterSquare(100, 40); got != (Crop{X: 30, Y: 0, W: 40, H: 40}) {
		t.Fatalf("%+v", got)
	}
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
