package poster

import "testing"

func TestReferenceFacesUsesTheStoredFrameSize(t *testing.T) {
	got := ReferenceFaces([]StoredFace{{
		X: 100, Y: 50, W: 40, H: 80, FrameW: 1280, FrameH: 720, Score: 0.9,
	}})
	if len(got) != 1 {
		t.Fatalf("faces: got %d", len(got))
	}
	wantX := 100.0 * 1920 / 1280
	wantY := 50.0 * 1080 / 720
	if got[0].X != wantX || got[0].Y != wantY {
		t.Fatalf("origin: got %v,%v", got[0].X, got[0].Y)
	}
	if got[0].W != 40.0*1920/1280 || got[0].H != 80.0*1080/720 {
		t.Fatalf("size: got %v x %v", got[0].W, got[0].H)
	}
}
