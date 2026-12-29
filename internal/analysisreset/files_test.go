package analysisreset

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveCaptionSidecarsLeavesTheVideo(t *testing.T) {
	dir := t.TempDir()
	id := "27102576-1c38-5193-add4-e8fedfab63ac"
	keep := []string{
		id + ".video.mp4",
		"other.captions.en.vtt",
		id + ".en.vtt",
	}
	drop := []string{
		id + ".captions.en.vtt",
		id + ".captions.en.src.vtt",
		id + ".captions.und.vtt",
	}
	for _, name := range append(keep, drop...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "seek"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "seek", id+".captions.en.vtt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	n, err := RemoveCaptionSidecars(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(drop) {
		t.Fatalf("removed %d, want %d", n, len(drop))
	}
	for _, name := range keep {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("removed %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "seek", id+".captions.en.vtt")); err != nil {
		t.Fatal(err)
	}
	for _, name := range drop {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s still present", name)
		}
	}
}
