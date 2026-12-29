package download

import (
	"errors"
	"testing"

	"thirdcoast.systems/rewind/internal/storage"
)

func TestDownloadVolumeGateUsesStrictestThresholdForSameRoot(t *testing.T) {
	root := t.TempDir()
	volume, err := storage.InspectVolume(root)
	if err != nil {
		t.Fatal(err)
	}
	err = checkDownloadVolumeThresholds([]downloadVolumeThreshold{
		{Root: root, MinBytes: 0, MinPercent: 0},
		{Root: root, MinBytes: volume.TotalBytes + 1, MinPercent: 0},
	})
	if !errors.Is(err, storage.ErrDiskLow) {
		t.Fatalf("same-volume stricter requirement was ignored: %v", err)
	}
}
