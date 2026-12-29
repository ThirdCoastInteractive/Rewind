package creative

import (
	"context"
	"math"
	"sort"
)

type passageMatch struct {
	Start    int64   `json:"start_us"`
	Other    int64   `json:"other_start_us"`
	Duration int64   `json:"duration_us"`
	Score    float64 `json:"score"`
}

// Compare 250ms energy and brightness patterns across all offsets. Remove
// constant gain within each 3s window before comparing and ignore silence.
func audioMatches(a, b audioReport, self bool) []passageMatch {
	x, y := a.Energy, b.Energy
	var matches []passageMatch
	const size = 12
	for off := 1 - len(x); off < len(y); off++ {
		if self && off < size {
			continue
		}
		var sum, squares, bright, variation float64
		start := max(0, -off)
		last := -1
		for i := start; i < min(len(x), len(y)-off); i++ {
			add := func(k int, sign float64) {
				u, v := x[k], y[k+off]
				delta := u.DB - v.DB
				sum += sign * delta
				squares += sign * delta * delta
				bright += sign * math.Abs(u.Brightness-v.Brightness)
				if k > 0 {
					variation += sign * math.Abs(u.DB-x[k-1].DB)
				}
			}
			add(i, 1)
			if i >= start+size {
				add(i-size, -1)
			}
			if i+1 < start+size || variation < 3 {
				continue
			}
			deviation := math.Sqrt(max(0, squares/size-math.Pow(sum/size, 2)))
			score := 1 - deviation/10 - bright/size*2
			if score < .78 {
				continue
			}
			t := x[i-size+1].Time
			if last != -1 && t <= matches[last].Start+matches[last].Duration {
				matches[last].Duration = x[i].Time + 250000 - matches[last].Start
			} else if len(matches) < 20000 {
				matches = append(matches, passageMatch{t, y[i-size+1+off].Time, size * 250000, audioRound(score)})
				last = len(matches) - 1
			}
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		return float64(matches[i].Duration)*matches[i].Score > float64(matches[j].Duration)*matches[j].Score
	})
	return matches[:min(len(matches), 12)]
}

func audioCompare(ctx context.Context, s Service, p Project, in map[string]any) (Result, error) {
	var w struct {
		audioWindow
		Other         string `json:"other"`
		OtherStart    int64  `json:"other_start_us"`
		OtherDuration int64  `json:"other_duration_us"`
	}
	if err := audioDecode(in, &w); err != nil {
		return Result{}, err
	}
	a, err := w.analyze(ctx, s, p)
	if err != nil {
		return Result{}, err
	}
	b := a
	if w.Other != "" {
		if w.OtherDuration == 0 {
			w.OtherDuration = w.Duration
		}
		b, err = (audioWindow{Source: w.Other, Start: w.OtherStart, Duration: w.OtherDuration}).analyze(ctx, s, p)
		if err != nil {
			return Result{}, err
		}
	}
	summarize := func(r audioReport) any {
		var sections []audioMark
		for _, m := range r.Markers {
			if m.Kind == "section" {
				sections = append(sections, m)
			}
		}
		return map[string]any{"source": r.Source, "tempo": r.Tempo, "sections": sections, "mastering": r.Mastering, "duration_us": r.Duration}
	}
	target := min(a.Mastering.Integrated, b.Mastering.Integrated)
	return Result{Value: map[string]any{"a": summarize(a), "b": summarize(b), "matches": audioMatches(a, b, w.Other == ""), "gain_a_db": audioRound(target - a.Mastering.Integrated), "gain_b_db": audioRound(target - b.Mastering.Integrated), "lufs_difference": audioRound(b.Mastering.Integrated - a.Mastering.Integrated), "duration_difference_us": b.Duration - a.Duration, "range_difference_lu": audioRound(b.Mastering.Range - a.Mastering.Range)}}, nil
}
