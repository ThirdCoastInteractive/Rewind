package storage

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// ErrDiskLow means a volume is below its configured free-space reserve.
var ErrDiskLow = errors.New("disk low")

// VolumeCapacity includes the live capacity and the effective reserve for a root.
type VolumeCapacity struct {
	Volume
	MinFreeBytes   uint64
	MinFreePercent int
	RequiredBytes  uint64
}

// InspectVolume reports capacity for root and surfaces stat failures.
func InspectVolume(root string) (Volume, error) {
	if strings.TrimSpace(root) == "" {
		root = MediaRoot()
	}
	total, free, err := diskUsage(root)
	if err != nil {
		return Volume{}, fmt.Errorf("inspect storage volume %q: %w", root, err)
	}
	if free > total {
		return Volume{}, fmt.Errorf("inspect storage volume %q: free bytes exceed total", root)
	}
	return Volume{Path: root, TotalBytes: total, FreeBytes: free, UsedBytes: total - free}, nil
}

// CheckMinimumFree fails closed when capacity cannot be measured and rejects
// work when free bytes are below the larger of the byte and percentage reserves.
func CheckMinimumFree(root string, minBytes uint64, minPercent int) (VolumeCapacity, error) {
	if minPercent < 0 || minPercent > 100 {
		return VolumeCapacity{}, fmt.Errorf("minimum free percent must be between 0 and 100")
	}
	volume, err := InspectVolume(root)
	if err != nil {
		return VolumeCapacity{}, err
	}
	required, err := RequiredFreeBytes(volume.TotalBytes, minBytes, minPercent)
	if err != nil {
		return VolumeCapacity{}, err
	}
	capacity := VolumeCapacity{Volume: volume, MinFreeBytes: minBytes, MinFreePercent: minPercent, RequiredBytes: required}
	if volume.FreeBytes < required {
		return capacity, fmt.Errorf("%w: %s has %s, need %s", ErrDiskLow, volume.Path, humanBytes(volume.FreeBytes), humanBytes(required))
	}
	return capacity, nil
}

// RequiredFreeBytes returns the larger configured floor, rounding a percentage
// requirement up so it is never weaker than the requested fraction.
func RequiredFreeBytes(total, minBytes uint64, minPercent int) (uint64, error) {
	if minPercent < 0 || minPercent > 100 {
		return 0, fmt.Errorf("minimum free percent must be between 0 and 100")
	}
	percentBytes := total/100*uint64(minPercent) + (total%100*uint64(minPercent)+99)/100
	if percentBytes > minBytes {
		return percentBytes, nil
	}
	return minBytes, nil
}

func humanBytes(value uint64) string {
	const unit = uint64(1024)
	if value < unit {
		return fmt.Sprintf("%d B", value)
	}
	exp := 0
	for n := value / unit; n >= unit && exp < 5; n /= unit {
		exp++
	}
	div := math.Pow(float64(unit), float64(exp+1))
	return fmt.Sprintf("%.1f %ciB", float64(value)/div, "KMGTPE"[exp])
}
