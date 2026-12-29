package vision

import (
	"math"
	"sort"

	"thirdcoast.systems/rewind/internal/deadzone"
)

type faceSceneSample struct {
	index int // Position in the existing time-based checkpoint, including for pre-upgrade jobs.
	time  float64
	end   float64 // Exclusive end of this shot or usable range.
}

// Choose an interior frame per shot. In fast-cut sequences, keep the longest
// candidate per 30-second window. A held shot contributes one frame in total.
func sceneFaceSamples(start, end, interval float64, sigs []BlockSig, times []float64, zones []deadzone.Span) []faceSceneSample {
	live := [][2]float64{{start, end}}
	for _, zone := range zones {
		live = deadzone.Subtract(live, zone)
	}
	var cuts []float64
	for i := 1; i < len(sigs); i++ {
		if sceneCut(sigs[i-1], sigs[i]) {
			cuts = append(cuts, times[i])
		}
	}
	var plan []faceSceneSample
	slotsPerWindow := int(math.Ceil(30 / interval))
	lastWindow := -1
	var longest float64
	for _, span := range live {
		nextCut := sort.Search(len(cuts), func(i int) bool { return cuts[i] > span[0] })
		for from := span[0]; from < span[1]; {
			to := span[1]
			if len(sigs) == 0 {
				// Media can arrive before its seek sheets. Keep that scan sparse as well.
				to = min(to, from+60)
			} else if nextCut < len(cuts) {
				to = min(to, cuts[nextCut])
				nextCut++
			}
			duration := to - from
			mid := from + duration/2
			index := int((mid - start) / interval)
			window := index / slotsPerWindow
			sample := faceSceneSample{index: index, time: mid, end: to}
			if window != lastWindow {
				plan = append(plan, sample)
				lastWindow, longest = window, duration
			} else if duration > longest {
				plan[len(plan)-1] = sample
				longest = duration
			}
			from = to
		}
	}
	return plan
}

// A moving hand or changing caption can light up a single thumbnail block.
// Require a broad change in brightness or a strong change in several blocks.
func sceneCut(prev, curr BlockSig) bool {
	total, strong := 0, 0
	for i, value := range curr {
		delta := absInt(int(value) - int(prev[i]))
		total += delta
		if delta >= shotBlockCut {
			strong++
		}
	}
	return total >= len(prev)*shotMeanCut || strong >= 4
}

func faceSampleBatch(plan []faceSceneSample, next, total int) ([]faceSceneSample, int, bool) {
	first := sort.Search(len(plan), func(i int) bool { return plan[i].index >= next })
	const batchSize = 32
	remaining := plan[first:]
	if len(remaining) <= batchSize {
		return remaining, total, true
	}
	return remaining[:batchSize], remaining[batchSize-1].index + 1, false
}
