package storage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func TestQuarantineRetryLeavesRecreatedDirectoryUntouched(t *testing.T) {
	root := t.TempDir()
	video, item := uuid.New(), uuid.New()
	dir := filepath.Join(root, video.String())
	if err := os.MkdirAll(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nested", "source.mp4"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := markCleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	quarantine, err := cleanupDirectory(root, video, item)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	newFile := filepath.Join(dir, "nested", "source.mp4")
	if err := os.WriteFile(newFile, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if again, err := cleanupDirectory(root, video, item); err != nil || again != quarantine {
		t.Fatalf("retry quarantine=%s err=%v", again, err)
	}
	if err := removeQuarantined(root, item, []string{filepath.Join("nested", "source.mp4")}); err != nil {
		t.Fatal(err)
	}
	if err := removeQuarantined(root, item, []string{filepath.Join("nested", "source.mp4")}); err != nil {
		t.Fatalf("retry removal: %v", err)
	}
	if data, err := os.ReadFile(newFile); err != nil || string(data) != "new" {
		t.Fatalf("recreated file=%q err=%v", data, err)
	}
}

func TestQuarantineRejectsUnexpectedFilesWithoutRemovingAnything(t *testing.T) {
	root := t.TempDir()
	video, item := uuid.New(), uuid.New()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"expected.mp4", "unexpected.mp4"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := markCleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	quarantine, err := cleanupDirectory(root, video, item)
	if err != nil {
		t.Fatal(err)
	}
	if err := removeQuarantined(root, item, []string{"expected.mp4"}); err == nil {
		t.Fatal("unexpected file accepted")
	}
	if _, err := os.Stat(filepath.Join(quarantine, "expected.mp4")); err != nil {
		t.Fatal("expected file removed before refusing extra file", err)
	}
	if _, err := os.Stat(filepath.Join(quarantine, "unexpected.mp4")); err != nil {
		t.Fatal("unexpected file removed", err)
	}
}

func TestQuarantineRejectsUnmarkedAndEscapingPaths(t *testing.T) {
	root := t.TempDir()
	video, item := uuid.New(), uuid.New()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := cleanupDirectory(root, video, item); err == nil {
		t.Fatal("unmarked directory moved")
	}
	if err := markCleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	if _, err := cleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	if err := removeQuarantined(root, item, []string{filepath.Join("..", "outside")}); err == nil {
		t.Fatal("escaping path accepted")
	}
}

func TestCleanupSnapshotRejectsReplacedFile(t *testing.T) {
	root := t.TempDir()
	video, item := uuid.New(), uuid.New()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source.mp4")
	if err := os.WriteFile(path, []byte("same bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := markCleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	if err := snapshotCleanupFiles(root, video, item, []string{"source.mp4"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("same bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	quarantine, err := cleanupDirectory(root, video, item)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyCleanupSnapshot(root, quarantine, item, []string{"source.mp4"}); err == nil {
		t.Fatal("replacement file accepted despite different identity")
	}
	if data, err := os.ReadFile(filepath.Join(quarantine, "source.mp4")); err != nil || string(data) != "same bytes" {
		t.Fatalf("replacement lost: %q %v", data, err)
	}
}

func TestCleanupSnapshotSurvivesPartialRemoval(t *testing.T) {
	root := t.TempDir()
	video, item := uuid.New(), uuid.New()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source.mp4"), []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := markCleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	if err := snapshotCleanupFiles(root, video, item, []string{"source.mp4"}); err != nil {
		t.Fatal(err)
	}
	quarantine, err := cleanupDirectory(root, video, item)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyCleanupSnapshot(root, quarantine, item, []string{"source.mp4"}); err != nil {
		t.Fatal(err)
	}
	if err := removeQuarantined(root, item, []string{"source.mp4"}); err != nil {
		t.Fatal(err)
	}
	if err := verifyCleanupSnapshot(root, quarantine, item, []string{"source.mp4"}); err != nil {
		t.Fatalf("partial-removal retry failed: %v", err)
	}
}

func TestCleanupSnapshotRejectsFileOutsideSourceDirectory(t *testing.T) {
	root := t.TempDir()
	video, item := uuid.New(), uuid.New()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := snapshotCleanupFiles(root, video, item, []string{filepath.Join("..", "outside")}); err == nil {
		t.Fatal("snapshot accepted an escaping path")
	}
}

func TestCleanupSnapshotDetectsInPlaceChanges(t *testing.T) {
	root := t.TempDir()
	video, item := uuid.New(), uuid.New()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source.mp4")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := markCleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	if err := snapshotCleanupFiles(root, video, item, []string{"source.mp4"}); err != nil {
		t.Fatal(err)
	}
	stamps, err := stampCleanupSnapshot(root, item, []string{"source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed in place"), 0600); err != nil {
		t.Fatal(err)
	}
	quarantine, err := cleanupDirectory(root, video, item)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyCleanupStamps(root, quarantine, item, stamps); err == nil {
		t.Fatal("changed file passed snapshot verification")
	}
}
