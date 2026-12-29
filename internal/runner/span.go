// Package runner decides the next ML pass. It does not touch the database, the network, or a model.
package runner

import (
	"sort"
	"strings"
)

const (
	// SpanSeconds is one saved Whisper window. The last window is whatever remains of the file.
	SpanSeconds = 300
	// LeadInSeconds is audio Whisper may hear before the saved span. It is not part of that span.
	LeadInSeconds = 15
)

// Cue is one transcript cue on the source timeline.
type Cue struct {
	Start float64
	End   float64
	Text  string
}

// NextSpan returns the first hole in saved coverage.
// A gap of one second or less still counts as covered.
// leadIn is zero for a span that starts at zero.
func NextSpan(covered [][2]float64, duration float64) (start, end, leadIn float64, ok bool) {
	if duration <= 0 {
		return 0, 0, 0, false
	}
	cursor := coveredCursor(covered)
	if cursor >= duration || (cursor > 0 && duration-cursor <= 1) {
		return 0, 0, 0, false
	}
	start = cursor
	end = start + SpanSeconds
	if end > duration {
		end = duration
	}
	if start > 0 {
		leadIn = LeadInSeconds
	}
	return start, end, leadIn, true
}

// coveredCursor walks coverage from zero. A gap of one second or less does not open a hole.
func coveredCursor(covered [][2]float64) float64 {
	ranges := append([][2]float64(nil), covered...)
	sort.Slice(ranges, func(i, j int) bool { return ranges[i][0] < ranges[j][0] })
	cursor := 0.0
	for _, r := range ranges {
		if r[1] <= r[0] || r[1] <= cursor {
			continue
		}
		if r[0] > cursor+1 {
			break
		}
		cursor = r[1]
	}
	return cursor
}

// KeepOwn keeps cues that start in [start, end). Cues from the lead-in start earlier.
// An empty result is a valid span; this layer does not drop it.
func KeepOwn(cues []Cue, start, end float64) []Cue {
	if len(cues) == 0 {
		return cues
	}
	kept := make([]Cue, 0, len(cues))
	for _, c := range cues {
		if c.Start < start || c.Start >= end {
			continue
		}
		kept = append(kept, c)
	}
	return kept
}

// Join concatenates span text in order. It trims each part and does not insert a span marker.
func Join(parts []string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, " ")
}
