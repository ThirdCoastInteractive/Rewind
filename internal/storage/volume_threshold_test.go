package storage

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckMinimumFreeReportsCapacityAndThreshold(t *testing.T) {
	root := t.TempDir()
	volume, err := InspectVolume(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := CheckMinimumFree(root, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != volume.Path || got.FreeBytes > got.TotalBytes || got.RequiredBytes != 0 {
		t.Fatalf("capacity = %+v, inspected = %+v", got, volume)
	}

	_, err = CheckMinimumFree(root, volume.TotalBytes+1, 0)
	if !errors.Is(err, ErrDiskLow) || !strings.Contains(err.Error(), root) || !strings.Contains(err.Error(), "need") {
		t.Fatalf("low space error = %v", err)
	}
}

func TestCheckMinimumFreeFailsClosed(t *testing.T) {
	if _, err := CheckMinimumFree(t.TempDir()+"/missing", 0, 0); err == nil || errors.Is(err, ErrDiskLow) {
		t.Fatalf("missing volume error = %v", err)
	}
	if _, err := CheckMinimumFree(t.TempDir(), 0, 101); err == nil {
		t.Fatal("accepted percent above 100")
	}
}

func TestRequiredFreeBytesUsesLargerRoundedThreshold(t *testing.T) {
	got, err := RequiredFreeBytes(1001, 5, 1)
	if err != nil || got != 11 {
		t.Fatalf("required bytes=%d err=%v, want 11", got, err)
	}
	got, err = RequiredFreeBytes(1001, 20, 1)
	if err != nil || got != 20 {
		t.Fatalf("required bytes=%d err=%v, want 20", got, err)
	}
}
