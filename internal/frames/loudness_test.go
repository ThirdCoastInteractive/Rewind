package frames

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func TestReadRMSBucketsUsesPerSecondRMSAndPartialFinalWindow(t *testing.T) {
	var raw bytes.Buffer
	for _, sample := range []float32{1, -1, 1, -1, 0, 0} {
		if err := binary.Write(&raw, binary.LittleEndian, sample); err != nil {
			t.Fatal(err)
		}
	}
	got, err := readRMSBuckets(&raw, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Second != 0 || got[1].Second != 1 {
		t.Fatalf("buckets = %+v", got)
	}
	if math.Abs(got[0].RMS-1) > 1e-6 || math.Abs(got[1].RMS) > 1e-6 {
		t.Fatalf("RMS buckets = %+v", got)
	}
}
