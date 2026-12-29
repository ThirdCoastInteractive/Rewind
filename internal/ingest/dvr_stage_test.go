package ingest

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"thirdcoast.systems/rewind/internal/livedvr"
)

func TestReadyDVRRemuxMatchesJobAndSource(t *testing.T) {
	root := t.TempDir()
	spool, archive := filepath.Join(root, "job", "recording"), filepath.Join(root, "vid")
	for _, dir := range []string{spool, archive} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(spool, "input.mp4")
	master := filepath.Join(archive, "vid.video.mp4")
	preview := filepath.Join(archive, livedvr.Name("vid", "job"))
	data := make([]byte, 4<<20)
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(src)
	write(preview)
	if stagedDVRMaster(src, master) != "" {
		t.Fatal("no checkpoint")
	}
	ready := filepath.Join(archive, fmt.Sprintf(".dvr-job-%d-%x.ready.mp4", len(data), sha256.Sum256(data[:3<<20])))
	write(ready)
	if stagedDVRMaster(src, master) != ready {
		t.Fatal("matching checkpoint not recognized")
	}
	for _, offset := range []int{0, 2 << 20, len(data) - 1} {
		data[offset] = 1
		write(src)
		if stagedDVRMaster(src, master) != "" {
			t.Fatal("stale checkpoint accepted")
		}
		data[offset] = 0
	}
	write(src)
	if err := os.Remove(preview); err != nil {
		t.Fatal(err)
	}
	if stagedDVRMaster(src, master) != "" {
		t.Fatal("missing preview accepted")
	}
}
