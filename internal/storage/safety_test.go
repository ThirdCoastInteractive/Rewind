package storage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func TestArchiveProjectsIgnoresOnlyStitchBlockers(t *testing.T) {
	if ignoresBlocker("stitch_project", false, true) != true {
		t.Fatal("archive option should clear a stitch project blocker")
	}
	if ignoresBlocker("stitch_project", true, false) {
		t.Fatal("force must not clear a stitch project blocker")
	}
	if ignoresBlocker("clip", false, true) {
		t.Fatal("archive option must not clear a clip blocker")
	}
	if !ignoresBlocker("clip", true, false) {
		t.Fatal("force should clear a clip blocker")
	}
	if ignoresBlocker("export_job", true, true) {
		t.Fatal("export jobs stay blocking")
	}
}

func TestMissingMediaFilesCountAsZero(t *testing.T) {
	root := t.TempDir()
	files, bytes, err := listVideoFiles(root, mediaRow{id: uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 || bytes != 0 {
		t.Fatalf("missing files = %v, %d bytes", files, bytes)
	}
}

func TestPurgeRetryDropsAbsentPathsWithoutDeletingRecreatedFiles(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, uuid.NewString(), "seek", "seek.json")
	existing := filepath.Join(root, uuid.NewString(), "video.mp4")
	if err := os.MkdirAll(filepath.Dir(existing), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existing, []byte("pending"), 0600); err != nil {
		t.Fatal(err)
	}
	paths, err := existingPurgePaths(root, []string{missing, existing})
	if err != nil || len(paths) != 1 || paths[0] != existing {
		t.Fatalf("retry paths=%v err=%v", paths, err)
	}
	if err := os.MkdirAll(filepath.Dir(missing), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(missing, []byte("new asset"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if err := safeRemove(root, path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(missing); err != nil {
		t.Fatalf("recreated path must not be removed by this attempt: %v", err)
	}
	if _, err := existingPurgePaths(root, []string{filepath.Join(t.TempDir(), "absent.mp4")}); err == nil {
		t.Fatal("absent outside-root path bypassed containment")
	}
}

func TestPurgeRetryRetainsDanglingSymlinkForValidation(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "dangling")
	if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	paths, err := existingPurgePaths(root, []string{link})
	if err != nil || len(paths) != 1 {
		t.Fatalf("symlink must still undergo ownership validation: paths=%v err=%v", paths, err)
	}
}

func TestDeletePathsCannotEscapeMediaRoot(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	outside := filepath.Join(external, "keep.mp4")
	if err := os.WriteFile(outside, []byte("do not remove"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := safeRemove(root, outside); err == nil {
		t.Fatal("safeRemove accepted a path outside the media root")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside file changed: %v", err)
	}

	id := uuid.NewString()
	videoDir := filepath.Join(root, id)
	if err := os.MkdirAll(videoDir, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(videoDir, "escape")
	if err := os.Symlink(external, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	path := filepath.Join(link, "keep.mp4")
	if err := safeRemove(root, path); err == nil {
		t.Fatal("safeRemove followed a symlink outside the media root")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("symlink target changed: %v", err)
	}
	files, bytes, err := listVideoFiles(root, mediaRow{id: id, path: &path})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 || bytes != 0 {
		t.Fatalf("symlink escaped file listing: %v, %d bytes", files, bytes)
	}
}
