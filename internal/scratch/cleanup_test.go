package scratch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestCleanupProtectsActiveAndUnrecognizedFiles(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-48 * time.Hour)
	age := func(p string) {
		t.Helper()
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	makeFile := func(sub string) string {
		t.Helper()
		path := filepath.Join(root, sub)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
		age(path)
		age(filepath.Dir(path))
		return path
	}
	proof := "segments/00000000-0000-0000-0000-000000000000/" + strings.Repeat("a", 64) + "/"
	expired := []string{makeFile("stitch/.stitch-parts-123/part-0.nut"), makeFile("stitch/.stitch-parts-123/timeline.ffconcat"), makeFile(proof + "tmp12345678/canonical.sqlite")}
	keep := []string{
		makeFile("stitch/final.mp4"), makeFile("stitch/.stitch-parts-123x/part-1.nut"),
		makeFile("stitch/.stitch-parts-11/part-1.nut"), makeFile("stitch/.stitch-parts-11/keep.mp4"),
		makeFile(proof + "segments/part-1.bin"), makeFile(proof + "manifest.json"),
		makeFile(proof + "tmpabcdefgh/canonical.sqlite"), makeFile(proof + "tmpabcdefgh/canonical.sqlite-journal"),
		makeFile(proof + "cached/canonical.sqlite"),
	}
	live := makeFile("stitch/.stitch-parts-99/part-2.nut")
	fresh := makeFile(proof + "tmp87654321/canonical.sqlite")
	now := time.Now()
	for _, p := range []string{filepath.Dir(live), fresh} {
		if err := os.Chtimes(p, now, now); err != nil {
			t.Fatal(err)
		}
	}
	keep = append(keep, live, fresh)
	if err := os.Symlink(filepath.Dir(keep[0]), filepath.Join(root, "stitch", ".stitch-parts-7")); err == nil {
		keep = append(keep, filepath.Join(root, "stitch", ".stitch-parts-7"))
	}
	for i := 0; i < 2; i++ {
		n, err := sweep(context.Background(), root, "stitch", []*regexp.Regexp{renderDir}, renderFile, now.Add(-retention))
		if err != nil {
			t.Fatal(err)
		}
		m, err := sweep(context.Background(), root, "segments", []*regexp.Regexp{userDir, cacheDir, proofDir}, proofFile, now.Add(-retention))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 && (n != 8 || m != 4) || i == 1 && (n+m != 0) {
			t.Fatalf("sweep %d removed %d and %d bytes", i, n, m)
		}
	}
	for _, p := range expired {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("still present %s: %v", p, err)
		}
	}
	for _, p := range keep {
		if _, err := os.Lstat(p); err != nil {
			t.Error(err)
		}
	}
}
