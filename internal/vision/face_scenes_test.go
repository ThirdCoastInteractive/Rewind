package vision

import (
	"slices"
	"testing"

	"thirdcoast.systems/rewind/internal/deadzone"
)

func TestSceneFaceSamples(t *testing.T) {
	sigs, times := sigRun(120, fillSig(10), nil)
	for i := 40; i < 80; i++ {
		sigs[i] = fillSig(130)
	}
	for _, tc := range []struct {
		name       string
		start, end float64
		sigs       []BlockSig
		zones      []deadzone.Span
		want       []float64
	}{
		{"three shots including a return", 0, 120, sigs, nil, []float64{20, 60, 100}},
		{"one held shot", 0, 39, sigs, nil, []float64{19.5}},
		{"clip range", 45, 75, sigs, nil, []float64{60}},
		{"skip through a cut", 0, 120, sigs, []deadzone.Span{{Start: 30, End: 65}}, []float64{15, 72.5, 100}},
		{"entirely skipped", 0, 120, sigs, []deadzone.Span{{Start: 0, End: 120}}, nil},
		{"no thumbnails", 0, 130, nil, nil, []float64{30, 90, 125}},
		{"short video", 0, .4, nil, nil, []float64{.2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []float64
			for _, s := range sceneFaceSamples(tc.start, tc.end, 5, tc.sigs, times, tc.zones) {
				got = append(got, s.time)
				if s.time >= s.end || s.end > tc.end || deadzone.PointInside(s.time, tc.zones) {
					t.Fatalf("invalid representative %+v", s)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("frame times %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRapidCutsPreferLongerShotsAndResume(t *testing.T) {
	sigs, times := sigRun(1800, fillSig(0), nil)
	for i := range sigs {
		// Each 30-second window starts with a short flash then holds a new shot.
		if i%30 != 0 {
			sigs[i] = fillSig(100)
		}
	}
	plan := sceneFaceSamples(0, 1800, 5, sigs, times, nil)
	if len(plan) != 60 || plan[0].time != 15.5 || plan[59].time != 1785.5 {
		t.Fatalf("rapid-cut plan: %+v", plan)
	}
	first, cursor, done := faceSampleBatch(plan, 0, 360)
	if done || len(first) != 32 {
		t.Fatalf("first batch has %d frames, done=%v", len(first), done)
	}
	last, cursor, done := faceSampleBatch(plan, cursor, 360)
	if !done || cursor != 360 || !slices.Equal(append(slices.Clone(first), last...), plan) {
		t.Fatalf("invalid resume at %d", cursor)
	}
	// A legacy five-second scan may have stopped between two chosen frames.
	resumed, _, _ := faceSampleBatch(plan, 5, 360)
	if resumed[0].index != 9 {
		t.Fatalf("legacy cursor repeated or missed a frame: %+v", resumed[0])
	}
}

func TestLocalMotionDoesNotSplitHeldFaceScene(t *testing.T) {
	sigs, times := sigRun(180, fillSig(60), nil)
	for i := range sigs {
		sigs[i][i%32] = 190
	}
	plan := sceneFaceSamples(0, 180, 5, sigs, times, nil)
	if len(plan) != 1 || plan[0].time != 90 {
		t.Fatalf("held shot with localized motion produced %+v", plan)
	}
}
