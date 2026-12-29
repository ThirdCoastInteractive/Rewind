package censor

import (
	"math"
	"strings"
)

// TimingResolution describes evidence for one original placement, including
// placements reused on multiple cuts. Start and End are source seconds.
type TimingResolution struct {
	Target   TimingTarget `json:"target"`
	Resolved bool         `json:"resolved"`
	Reason   string       `json:"reason"`
	Start    float64      `json:"start,omitempty"`
	End      float64      `json:"end,omitempty"`
}

func sameOccurrence(a, b TimingTarget) bool {
	if a.VideoID != b.VideoID || !strings.EqualFold(a.Word, b.Word) {
		return false
	}
	if a.Occurrence == nil || b.Occurrence == nil {
		return a.Occurrence == nil && b.Occurrence == nil && a.SourceTime == b.SourceTime
	}
	return a.Occurrence.Fingerprint == b.Occurrence.Fingerprint && a.Occurrence.Index == b.Occurrence.Index
}

// ResolveTimingTargets must be called with hits from one recording under
// the original lexicon. A changed cue cannot inherit an old token index.
// Legacy failures have no identity and need a single nearby occurrence.
func ResolveTimingTargets(targets []TimingTarget, hits []Hit) []TimingResolution {
	out := make([]TimingResolution, len(targets))
	used := map[int]int{}
	for i, t := range targets {
		r := &out[i]
		*r = TimingResolution{Target: t, Reason: "original occurrence missing or changed"}
		if t.VideoID == "" || strings.TrimSpace(t.Word) == "" || !finiteFloat(t.SourceTime) || t.SourceTime < 0 {
			continue
		}
		found := -1
		for j, h := range hits {
			if !strings.EqualFold(strings.TrimSpace(t.Word), strings.TrimSpace(h.Word)) {
				continue
			}
			if original := t.Occurrence; original != nil {
				if original.Fingerprint == "" || original.Index < 0 || h.Occurrence == nil ||
					h.Occurrence.Fingerprint != original.Fingerprint || h.Occurrence.Index != original.Index {
					continue
				}
			} else if h.Aligned {
				if math.Abs(h.Start-t.SourceTime) > .5 {
					continue
				}
			} else if t.SourceTime < h.CueStart-.5 || t.SourceTime > h.CueEnd+.5 {
				continue
			}
			if found >= 0 {
				found = -1
				r.Reason = "ambiguous repeated occurrence"
				break
			}
			found = j
		}
		if found < 0 {
			continue
		}
		h := hits[found]
		if !h.Aligned || !finiteFloat(h.Start) || !finiteFloat(h.End) || h.Start < 0 || h.End <= h.Start {
			r.Reason = "missing usable interval"
			continue
		}
		if !h.SourceMeasured {
			r.Reason = "interval lacks acoustic confirmation"
			continue
		}
		if prev, ok := used[found]; ok && (!sameOccurrence(t, targets[prev]) || !out[prev].Resolved) {
			r.Reason = "one measurement matched different occurrences"
			out[prev] = TimingResolution{Target: targets[prev], Reason: r.Reason}
			continue
		}
		if _, ok := used[found]; !ok {
			used[found] = i
		}
		r.Resolved, r.Reason, r.Start, r.End = true, "acoustically confirmed", h.Start, h.End
	}
	return out
}
