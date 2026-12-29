package mcp

import "testing"

func TestMeterOverlapAndWaveformSlice(t *testing.T) {
	extra, length, ok := overlapUS(1_000_000, 2_000_000, 2_000_000, 4_000_000)
	if !ok || extra != 1_000_000 || length != 1_000_000 {
		t.Fatalf("overlap %d %d %v", extra, length, ok)
	}
	if _, _, ok := overlapUS(0, 1_000, 2_000, 3_000); ok {
		t.Fatal("disjoint ranges overlapped")
	}
	peaks := []int16{1, 2, 3, 4, 5, 6, 7, 8}
	got := sliceWaveform(peaks, 0.5, 1_000_000, 1_000_000)
	if len(got) != 2 || got[0] != 3 || got[1] != 4 {
		t.Fatalf("slice %+v", got)
	}
}
