package censor

import (
	"fmt"
	"strings"
)

// Gap is one flagged token inside a used source range that has no valid word time.
type Gap struct {
	VideoID    string  `json:"video_id"`
	CueStart   float64 `json:"cue_start"`
	CueEnd     float64 `json:"cue_end"`
	Token      string  `json:"token"`
	Occurrence int     `json:"occurrence"`
	Reason     string  `json:"reason"`
}

// UsedRangeGaps reports flagged tokens that overlap a cut and lack a valid word time.
// A cue outside every cut is ignored. Occurrence counts repeated tokens in one cue.
func UsedRangeGaps(cues []RichCue, cuts []Cut, opt Options) []Gap {
	if !opt.Enabled || len(cues) == 0 || len(cuts) == 0 {
		return nil
	}
	opt.Normalize()
	seen := map[string]int{}
	var gaps []Gap
	for _, hit := range WordHits(cues, opt) {
		if hit.Aligned {
			continue
		}
		for _, cut := range cuts {
			if !cut.OverlapsSource(hit.CueStart, hit.CueEnd) {
				continue
			}
			key := cut.VideoID + "\x00" + fold(hit.Word) + "\x00" + fmt.Sprintf("%.3f", hit.CueStart)
			seen[key]++
			gaps = append(gaps, Gap{
				VideoID:    cut.VideoID,
				CueStart:   hit.CueStart,
				CueEnd:     hit.CueEnd,
				Token:      hit.Word,
				Occurrence: seen[key],
				Reason:     "missing word time",
			})
			break
		}
	}
	return gaps
}

// FormatGaps is the queue reason for flagged tokens that have no valid word time.
func FormatGaps(gaps []Gap) string {
	if len(gaps) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("word time missing")
	limit := len(gaps)
	if limit > 3 {
		limit = 3
	}
	for i := 0; i < limit; i++ {
		gap := gaps[i]
		fmt.Fprintf(&b, "; occurrence %d video %s cue %.3f-%.3f token %q", gap.Occurrence, gap.VideoID, gap.CueStart, gap.CueEnd, gap.Token)
	}
	if len(gaps) > limit {
		fmt.Fprintf(&b, "; %d more", len(gaps)-limit)
	}
	return b.String()
}

// CueNeedsAlignment reports a spoken cue whose text cannot be timed from stored words.
// A flagged token with no ordered valid timestamp needs alignment. So does speech
// that has no valid word time at all. A cue whose flagged tokens are already timed
// does not, even when some other token has no time.
func CueNeedsAlignment(cue RichCue, opt Options) bool {
	if !spokenCue(cue.Text) {
		return false
	}
	if !opt.Enabled {
		opt.Enabled = true
	}
	opt.Normalize()
	for _, hit := range WordHits([]RichCue{cue}, opt) {
		if !hit.Aligned {
			return true
		}
	}
	// Whisper can emit a single sound annotation over a long music bed.
	// It has no spoken words to force-align. Always check flagged tokens
	// first, including any user-defined vocabulary.
	if soundAnnotation(cue.Text) {
		return false
	}
	for _, word := range cue.Words {
		if WordValid(word, cue.Start, cue.End) {
			return false
		}
	}
	return true
}

// AlignSpans merges cues that need text-preserving alignment into ranges.
// windowEnd <= windowStart means the whole transcript. maxSpan is the longest
// range, in seconds. A non-positive maxSpan uses 300.
func AlignSpans(cues []RichCue, opt Options, windowStart, windowEnd, maxSpan float64) [][2]float64 {
	if maxSpan <= 0 {
		maxSpan = 300
	}
	limited := windowEnd > windowStart
	var ranges [][2]float64
	var cur0, cur1 float64
	open := false
	flush := func() {
		if open && cur1 > cur0 {
			ranges = append(ranges, [2]float64{cur0, cur1})
		}
		open = false
	}
	for _, cue := range cues {
		if limited && (cue.End <= windowStart || cue.Start >= windowEnd) {
			continue
		}
		if !CueNeedsAlignment(cue, opt) {
			flush()
			continue
		}
		start, end := cue.Start, cue.End
		if limited {
			if start < windowStart {
				start = windowStart
			}
			if end > windowEnd {
				end = windowEnd
			}
		}
		if !(end > start) {
			continue
		}
		if !open {
			cur0, cur1, open = start, end, true
			continue
		}
		if start-cur1 <= 2 && end-cur0 <= maxSpan {
			if end > cur1 {
				cur1 = end
			}
			continue
		}
		flush()
		cur0, cur1, open = start, end, true
	}
	flush()
	return ranges
}

func soundAnnotation(text string) bool {
	text = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(text), "."))
	if strings.Trim(text, "♪♫♬… ") == "" {
		return true
	}
	if len(text) < 3 {
		return false
	}
	switch [2]byte{text[0], text[len(text)-1]} {
	case [2]byte{'[', ']'}, [2]byte{'(', ')'}, [2]byte{'*', '*'}:
		switch strings.ToLower(strings.TrimSpace(text[1 : len(text)-1])) {
		case "singing", "music", "music playing", "sad music", "laughs", "laughing", "screaming", "applause", "laughter":
			return true
		}
	}
	return false
}

func spokenCue(text string) bool {
	text = strings.ToLower(strings.TrimSpace(text))
	switch text {
	case "", "[music]", "(music)", "[applause]", "(applause)", "[laughter]", "(laughter)", "[silence]", "(silence)", "silence", "[blank_audio]", "[blank audio]", "(blank_audio)", "[no audio]", "(no audio)", "no audio":
		return false
	default:
		return true
	}
}
