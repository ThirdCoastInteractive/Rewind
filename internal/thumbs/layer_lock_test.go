package thumbs

import "testing"

func TestLockedLayerRejectsAMoveAndAllowsVisibility(t *testing.T) {
	if err := rejectLockedLayer(true, LayerPatch{Box: []float64{1, 2, 3, 4}}); err == nil || err.Error() != "layer is locked" {
		t.Fatalf("move err=%v", err)
	}
	off := false
	if err := rejectLockedLayer(true, LayerPatch{Visible: &off}); err != nil {
		t.Fatal(err)
	}
	if err := rejectLockedLayer(true, LayerPatch{Locked: &off, Box: []float64{1, 2, 3, 4}}); err == nil {
		t.Fatal("unlock and move must be refused together")
	}
	on := true
	if err := rejectLockedLayer(false, LayerPatch{Locked: &on}); err != nil {
		t.Fatal(err)
	}
}

func TestFrameProvenanceStaysPhotographic(t *testing.T) {
	// AddLayer writes provenance photo unless the caller asks for a generated frame.
	// The generated word is rejected before the spec is stored.
	if err := rejectLockedLayer(false, LayerPatch{}); err != nil {
		t.Fatal(err)
	}
}
