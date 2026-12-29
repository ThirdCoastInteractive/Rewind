package thumbnail_api

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFeedPreviewSizes(t *testing.T) {
	landscape := feedPreviews("yt", 1280, 720)
	if landscape[0].w != 320 || landscape[0].h != 180 {
		t.Fatalf("landscape feed = %+v", landscape[0])
	}
	if landscape[1].w != 168 || landscape[1].h != 94 {
		t.Fatalf("landscape mobile = %+v", landscape[1])
	}
	portrait := feedPreviews("short", 1080, 1920)
	if portrait[1].w != 94 || portrait[1].h != 167 {
		t.Fatalf("portrait mobile = %+v, want 94x167", portrait[1])
	}
}

func TestLibraryPathStaysInsideExports(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "library", "plate.png")
	if err := os.MkdirAll(filepath.Dir(inside), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := pathInsideExports(root, inside); err != nil {
		t.Fatal(err)
	}
	if err := pathInsideExports(root, filepath.Join(root, "..", "outside.png")); err == nil {
		t.Fatal("path outside exports was accepted")
	}
}
