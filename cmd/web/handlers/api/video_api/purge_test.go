package video_api

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMediaPurgeDatabaseFailureRetainsFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "video.mp4")
	if err := os.WriteFile(file, []byte("personal archive fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	dbErr := errors.New("commit failed")
	cleanupCalls := 0
	committed, err := commitPreparedMediaPurge(func() error { return dbErr }, func() error {
		cleanupCalls++
		return removeMediaPaths(nil, []string{dir})
	})
	if committed || !errors.Is(err, dbErr) || cleanupCalls != 0 {
		t.Fatalf("committed=%v err=%v cleanup calls=%d", committed, err, cleanupCalls)
	}
	if contents, err := os.ReadFile(file); err != nil || string(contents) != "personal archive fixture" {
		t.Fatalf("archive fixture changed after database failure: %q %v", contents, err)
	}
}

func TestMediaPurgeCleanupAfterCommitAndMissingFileRetry(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "export.mp4")
	if err := os.WriteFile(file, []byte("export fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	dbCommitted := false
	cleanup := func() error {
		if !dbCommitted {
			t.Fatal("cleanup ran before database commit")
		}
		return removeMediaPaths([]string{file}, nil)
	}
	committed, err := commitPreparedMediaPurge(func() error {
		if _, err := os.Stat(file); err != nil {
			t.Fatal("file disappeared before commit", err)
		}
		dbCommitted = true
		return nil
	}, cleanup)
	if !committed || err != nil {
		t.Fatalf("committed=%v err=%v", committed, err)
	}
	if err := cleanup(); err != nil {
		t.Fatal("retry of missing export failed", err)
	}
}

func TestMediaPurgeCleanupFailureReportsCommittedAndRetainsPath(t *testing.T) {
	dir := t.TempDir()
	// Removing a nonempty directory as a file fails on both Windows and Unix.
	file := filepath.Join(dir, "retained.mp4")
	if err := os.WriteFile(file, []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	committed, err := commitPreparedMediaPurge(func() error { return nil }, func() error {
		return removeMediaPaths([]string{dir}, nil)
	})
	if !committed || err == nil {
		t.Fatalf("cleanup failure was not reported: committed=%v err=%v", committed, err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("failed cleanup did not preserve fixture", err)
	}
}
