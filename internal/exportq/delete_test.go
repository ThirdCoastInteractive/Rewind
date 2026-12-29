package exportq

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeleteAllowedStatuses(t *testing.T) {
	for _, status := range []string{"ready", "error", "cancelled"} {
		if !DeleteAllowed(status) {
			t.Fatalf("allowed %s", status)
		}
	}
	for _, status := range []string{"queued", "processing", "paused"} {
		if DeleteAllowed(status) {
			t.Fatalf("blocked %s", status)
		}
	}
}

func TestRemoveListedFilesReportsMissingAndFreesBytes(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(file, []byte("abcd"), 0o644); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(dir, "missing.mp4")
	blocked := filepath.Join(dir, "blocked")
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "child"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	deleted, missing, bytes, err := removeListedFiles([]string{file, gone})
	if err != nil || len(deleted) != 1 || deleted[0] != file || len(missing) != 1 || missing[0] != gone || bytes != 4 {
		t.Fatalf("deleted=%v missing=%v bytes=%d err=%v", deleted, missing, bytes, err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("file still present")
	}
	_, _, _, err = removeListedFiles([]string{blocked})
	if err == nil || !strings.Contains(err.Error(), blocked) {
		t.Fatal(err)
	}
}

func TestExportFileListSkipsAbsentPoster(t *testing.T) {
	dir := t.TempDir()
	id := "7632c058-0000-4000-8000-000000000001"
	got := exportFileList(id, filepath.Join(dir, "clip.mp4"), "", dir)
	if len(got) != 1 {
		t.Fatalf("%v", got)
	}
	poster := filepath.Join(dir, "stitch", id+".poster.png")
	if err := os.MkdirAll(filepath.Dir(poster), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(poster, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	got = exportFileList(id, filepath.Join(dir, "clip.mp4"), "", dir)
	if len(got) != 2 || got[1] != poster {
		t.Fatalf("%v", got)
	}
}
