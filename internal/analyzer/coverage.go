// Package analyzer holds Channel Analyzer calculations.
package analyzer

import (
	"sort"

	"thirdcoast.systems/rewind/pkg/captions"
)

// CueCoverage is the fraction of durationSeconds covered by cues, in [0,1].
// Empty cues or non-positive duration return 0. Overlapping cues are merged.
// The name stays off Coverage, which is the channel-scope transcript ratio.
func CueCoverage(cues []captions.Cue, durationSeconds int) float64 {
	if len(cues) == 0 || durationSeconds <= 0 {
		return 0
	}
	dur := float64(durationSeconds)
	spans := make([][2]float64, 0, len(cues))
	for _, cue := range cues {
		start, end := cue.Start, cue.End
		if end < start {
			continue
		}
		if start < 0 {
			start = 0
		}
		if end > dur {
			end = dur
		}
		if end > start {
			spans = append(spans, [2]float64{start, end})
		}
	}
	if len(spans) == 0 {
		return 0
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i][0] == spans[j][0] {
			return spans[i][1] < spans[j][1]
		}
		return spans[i][0] < spans[j][0]
	})
	covered := 0.0
	curStart, curEnd := spans[0][0], spans[0][1]
	for _, span := range spans[1:] {
		if span[0] <= curEnd {
			if span[1] > curEnd {
				curEnd = span[1]
			}
			continue
		}
		covered += curEnd - curStart
		curStart, curEnd = span[0], span[1]
	}
	covered += curEnd - curStart
	ratio := covered / dur
	if ratio > 1 {
		return 1
	}
	if ratio < 0 {
		return 0
	}
	return ratio
}
