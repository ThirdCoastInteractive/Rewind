package encode

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/livedvr"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

func TestDVRRecordingSource(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	root := t.TempDir()
	plugin.Use(plugin.Set{Blob: builtin.NewDisk(root)})
	const id = "11111111-1111-1111-1111-111111111111"
	dir := filepath.Join(root, id)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, id+".video.mp4")
	preview := filepath.Join(dir, livedvr.Name(id, "22222222-2222-2222-2222-222222222222"))
	foreign := filepath.Join(root, filepath.Base(preview))
	for _, p := range []string{archive, preview, foreign} {
		if err := os.WriteFile(p, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	got, cleanup, err := recordingSource(ctx, id, preview)
	if err != nil || got != preview {
		t.Fatalf("wanted DVR, got %q %v", got, err)
	}
	cleanup()
	asset, err := frames.Resolve(id, preview, 46000)
	if err != nil || asset.File != preview || asset.Duration != 46000 {
		t.Fatalf("frame asset %+v %v", asset, err)
	}
	if _, _, err := recordingSource(ctx, id, foreign); err == nil {
		t.Fatal("accepted path outside the recording directory")
	}
	if _, _, err := recordingSource(plugin.WithTenantScope(ctx, "tenant", true), id, preview); err == nil {
		t.Fatal("accepted local source inside tenant scope")
	}
	if err := os.Remove(preview); err != nil {
		t.Fatal(err)
	}
	if _, _, err := recordingSource(ctx, id, preview); err == nil {
		t.Fatal("missing DVR silently fell back to the older snapshot")
	}
	if got, _, err := recordingSource(ctx, id, archive); err != nil || got != "" {
		t.Fatalf("ordinary archive should retain conventional master lookup, got %q %v", got, err)
	}
}
