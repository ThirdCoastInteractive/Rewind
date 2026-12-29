package stitch

import "testing"

func TestLongRecordingSourceMicrosecondRoundTrip(t *testing.T) {
	const start int64 = 13018150000
	const length int64 = 100580000
	for i := int64(0); i < 100; i++ {
		a, b := float64(start+i)/1e6, float64(start+i+length)/1e6
		if SourceTimeUS(a) != start+i || SourceTimeUS(b-a) != length || SourceTimeUS(b) != start+i+length {
			t.Fatalf("lost a microsecond between %.9f and %.9f", a, b)
		}
	}
}
