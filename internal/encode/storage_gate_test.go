package encode

import (
	"context"
	"errors"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/storage"
)

func TestExportWriteGateRejectsLowSpaceBeforeStarting(t *testing.T) {
	root := t.TempDir()
	volume, err := storage.InspectVolume(root)
	if err != nil {
		t.Fatal(err)
	}
	if volume.TotalBytes >= uint64(^uint(0)>>1) {
		t.Skip("volume size does not fit configured integer")
	}
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{
		"storage.exports_min_free_bytes":   int(volume.TotalBytes + 1),
		"storage.exports_min_free_percent": 0,
	})
	if err := processExport(ctx, nil, root, "", nil); !errors.Is(err, storage.ErrDiskLow) {
		t.Fatalf("clip export start error = %v, want disk low", err)
	}
	if err := processStitch(ctx, nil, root, "", &db.FindAndLockPendingStitchJobRow{}); !errors.Is(err, storage.ErrDiskLow) {
		t.Fatalf("Stitch render start error = %v, want disk low", err)
	}
}
