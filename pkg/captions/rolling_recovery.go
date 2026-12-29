package captions

import (
	"math"
	"strings"
)

// RecoverRollingTimings replaces historical YouTube display echoes with the
// corresponding spoken intervals from the original VTT. It preserves cue text,
// order, and existing word arrays. The caller owns track selection and storage.
func RecoverRollingTimings(stored []Cue, raw string) ([]Cue, int, error) {
	if len(stored) == 0 || !inlineTime.MatchString(raw) {
		return stored, 0, nil
	}
	source, _, err := scanRaw(strings.NewReader(raw))
	if err != nil {
		return nil, 0, err
	}
	type echoKey struct {
		start, end float64
		text       string
	}
	// Use the actual echo interval, never a nearby line or a text-only match.
	// Duplicate source keys make the occurrence ambiguous.
	pairs := make(map[echoKey]int)
	for i := 1; i < len(source); i++ {
		echo := source[i]
		line, ok := rollingEcho(source[i-1], echo)
		if !ok {
			continue
		}
		key := echoKey{echo.start, echo.end, stripCueText(line)}
		if _, exists := pairs[key]; exists {
			pairs[key] = -1
		} else {
			pairs[key] = i - 1
		}
	}
	out, changed := stored, 0
	for i, cue := range stored {
		if len(cue.Words) != 0 {
			continue
		}
		idx, ok := pairs[echoKey{cue.Start, cue.End, cue.Text}]
		if !ok || idx < 0 {
			continue
		}
		spoken := source[idx]
		if !(spoken.end > spoken.start) || math.IsInf(spoken.end, 0) ||
			(i > 0 && stored[i-1].End > spoken.start) ||
			(i+1 < len(stored) && stored[i+1].Start < cue.End) {
			continue
		}
		line := spoken.lines[len(spoken.lines)-1]
		words := inlineWords(line, spoken.start, spoken.end)
		// A partial or malformed line cannot establish all word boundaries.
		if len(words) == 0 || LineText(words) != strings.TrimSpace(strings.TrimPrefix(cue.Text, ">>")) {
			continue
		}
		if changed == 0 {
			out = append([]Cue(nil), stored...)
		}
		out[i].Start, out[i].End, out[i].Words = spoken.start, spoken.end, words
		changed++
	}
	return out, changed, nil
}
