package analyzer

import (
	"math"
	"testing"

	"thirdcoast.systems/rewind/pkg/captions"
)

func TestCoverage(t *testing.T) {
	t.Parallel()

	cue := func(spans ...[2]float64) []captions.Cue {
		out := make([]captions.Cue, len(spans))
		for i, span := range spans {
			out[i] = captions.Cue{Start: span[0], End: span[1], Text: "x"}
		}
		return out
	}

	cases := []struct {
		name string
		cues []captions.Cue
		dur  int
		want float64
	}{
		{name: "empty cues", cues: nil, dur: 100, want: 0},
		{name: "empty slice", cues: []captions.Cue{}, dur: 100, want: 0},
		{name: "zero duration", cues: cue([2]float64{0, 10}), dur: 0, want: 0},
		{name: "negative duration", cues: cue([2]float64{0, 10}), dur: -3, want: 0},
		{name: "ten seconds of a hundred", cues: cue([2]float64{20, 30}), dur: 100, want: 0.1},
		{name: "overlap is not double counted", cues: cue([2]float64{0, 10}, [2]float64{5, 15}), dur: 100, want: 0.15},
		{name: "nested overlap", cues: cue([2]float64{0, 20}, [2]float64{5, 10}), dur: 100, want: 0.2},
		{name: "unsorted overlap", cues: cue([2]float64{40, 50}, [2]float64{0, 10}), dur: 100, want: 0.2},
		{name: "cue longer than the video clamps to 1", cues: cue([2]float64{0, 1000}), dur: 100, want: 1},
		{name: "cue extending past the end is clipped", cues: cue([2]float64{90, 500}), dur: 100, want: 0.1},
		{name: "touching cues", cues: cue([2]float64{0, 50}, [2]float64{50, 100}), dur: 100, want: 1},
		{name: "reversed cue", cues: cue([2]float64{15, 5}), dur: 100, want: 0},
		{name: "outside the video", cues: cue([2]float64{150, 160}), dur: 100, want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := CueCoverage(tc.cues, tc.dur)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("Coverage() = %v, want %v", got, tc.want)
			}
		})
	}
}
