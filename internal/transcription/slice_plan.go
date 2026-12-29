package transcription

import (
	"encoding/json"
	"fmt"
)

// PlanCaptionWorkSlice chooses a full pass, one slice, or no work.
// It follows PlanCaptionWork, but the slice length is the caller's.
// SliceSeconds stays the historical 5-minute span.
func PlanCaptionWorkSlice(hasRow bool, coverage []byte, duration, sliceSeconds float64) (CaptionPlan, error) {
	if duration <= LongFileSeconds {
		return CaptionPlan{Mode: CaptionFull}, nil
	}
	if hasRow && len(coverage) == 0 {
		return CaptionPlan{Mode: CaptionDone}, nil
	}
	var ranges [][2]float64
	if len(coverage) > 0 {
		if err := json.Unmarshal(coverage, &ranges); err != nil {
			return CaptionPlan{}, fmt.Errorf("transcript coverage: %w", err)
		}
	}
	start, end, ok := NextSlice(ranges, duration, sliceSeconds)
	if !ok {
		return CaptionPlan{Mode: CaptionDone}, nil
	}
	return CaptionPlan{Mode: CaptionSlice, Start: start, End: end, Yield: end < duration-1}, nil
}
