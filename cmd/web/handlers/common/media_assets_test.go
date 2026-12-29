package common

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMediaAssetStatesUseStoredVerification(t *testing.T) {
	dir := t.TempDir()
	coarse := filepath.Join(dir, "seek", "levels", "coarse")
	if err := os.MkdirAll(coarse, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(coarse, "seek-000.jpg"), []byte("fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "master.mp4")
	for _, tc := range []struct {
		raw  any
		want string
	}{
		{nil, "unverified"}, {true, "unverified"}, {false, "missing"},
		{map[string]any{"coarse": true}, "partial"},
		{map[string]any{"coarse": true, "medium": true, "fine": false}, "partial"},
		{map[string]any{"coarse": true, "medium": true, "fine": true}, "ready"},
	} {
		if got := MediaAssetStates(src, "fixture", map[string]any{"seek": tc.raw})["seek"]; got != tc.want {
			t.Errorf("%v: got %s, want %s", tc.raw, got, tc.want)
		}
	}
}
