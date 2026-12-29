package audiobeds

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileUsesAUDIO_DIR(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AUDIO_DIR", root)
	p := filepath.Join(root, "dies-irae-open.ogg")
	if err := os.WriteFile(p, make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	got := File("dies-irae-open")
	if got != p {
		t.Fatalf("got %q want %q", got, p)
	}
	if File("missing") != "" {
		t.Fatal("expected empty")
	}
}

func TestLookupResolvesUploadedSoundWithoutCreatingDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "audio")
	t.Setenv("AUDIO_DIR", root)
	if _, ok := Lookup("missing"); ok {
		t.Fatal("missing uploaded bed unexpectedly resolved")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("Lookup created audio directory: stat err=%v", err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "preview-beep.wav")
	if err := os.WriteFile(path, make([]byte, 512), 0o644); err != nil {
		t.Fatal(err)
	}
	bed, ok := Lookup("preview-beep")
	if !ok || bed.ID != "preview-beep" || bed.Path != path {
		t.Fatalf("bed=%+v ok=%v", bed, ok)
	}
	if _, ok := Lookup(path); ok {
		t.Fatal("Lookup accepted an arbitrary absolute path")
	}
}
