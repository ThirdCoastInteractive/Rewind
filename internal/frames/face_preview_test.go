package frames

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHasFacePreviewReadsOnlyTheStoredCrop(t *testing.T) {
	asset := Asset{}
	if HasFacePreview(asset, "123456789012345678901234", "00000000-0000-0000-0000-000000000001", 1, 0) {
		t.Fatal("missing directory reported a crop")
	}
	dir := t.TempDir()
	asset.Directory = dir
	const fingerprint = "123456789012345678901234"
	const setID = "00000000-0000-0000-0000-000000000001"
	if HasFacePreview(asset, fingerprint, setID, 3, 1) {
		t.Fatal("absent crop reported present")
	}
	path := filepath.Join(dir, ".rewind-face-previews", fingerprint, setID+"-3-1.jpg")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("jpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !HasFacePreview(asset, fingerprint, setID, 3, 1) {
		t.Fatal("stored crop was not reported")
	}
	if HasFacePreview(asset, fingerprint, setID, 3, 2) {
		t.Fatal("a different face index reported this crop")
	}
}
