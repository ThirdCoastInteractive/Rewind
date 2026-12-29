package upload_api

import (
	"errors"
	"os"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/internal/storage"
)

func TestTusMediaLimitKeepsCommittedBytes(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOWNLOADS_DIR", dir)
	t.Setenv("SPOOL_DIR", "")
	t.Setenv("EXPORTS_DIR", "")
	t.Setenv("REWIND_STORAGE_TARGET_GB", "1")
	st := tusState{ID: "fixture", Length: 20, Offset: 4}
	if err := os.WriteFile(partPath(dir, st.ID), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	release, err := storage.ReserveMedia(t.Context(), 1<<30-8)
	if err != nil {
		t.Fatal(err)
	}
	defer release(0)
	n, err := writeChunk(t.Context(), dir, &st, strings.NewReader("incoming"), 8)
	if n != 4 || !errors.Is(err, storage.ErrDiskLow) {
		t.Fatalf("offset=%d err=%v", n, err)
	}
	if b, err := os.ReadFile(partPath(dir, st.ID)); err != nil || string(b) != "keep" {
		t.Fatalf("committed file damaged: %q %v", b, err)
	}
}
