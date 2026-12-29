package thumbs

import (
	"testing"

	"thirdcoast.systems/rewind/internal/frames"
)

func TestLocalLoudnessPeaksSelectsLocalMaximaAndFallsBackToStrongest(t *testing.T) {
	points := []frames.RMSPoint{{Second: 0, RMS: .1}, {Second: 1, RMS: .5}, {Second: 2, RMS: .2}, {Second: 3, RMS: .7}, {Second: 4, RMS: .1}}
	got := localLoudnessPeaks(points, 0, 5)
	if len(got) != 2 || got[0].Second != 1 || got[1].Second != 3 {
		t.Fatalf("peaks = %+v", got)
	}
	got = localLoudnessPeaks([]frames.RMSPoint{{Second: 0, RMS: .2}, {Second: 1, RMS: .2}}, 0, 2)
	if len(got) != 1 || got[0].Second != 0 {
		t.Fatalf("flat fallback = %+v", got)
	}
}
