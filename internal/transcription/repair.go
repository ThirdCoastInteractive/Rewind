package transcription

import (
	"math"
	"sort"
	"strings"

	"thirdcoast.systems/rewind/pkg/captions"
)

// ReplaceRange splices source-timed replacement cues into a transcript, retaining
// the portions of boundary-crossing cues outside the repaired interval.
func ReplaceRange(old, replacement []captions.Cue, start, end float64) []captions.Cue {
	out := make([]captions.Cue, 0, len(old)+len(replacement))
	for _, cue := range old {
		if cue.End <= start || cue.Start >= end {
			out = append(out, cue)
			continue
		}
		if cue.Start < start {
			left := cue
			left.End = start
			if len(cue.Words) > 0 {
				left.Words = wordsWithinRange(cue.Words, left.Start, left.End)
				if len(left.Words) > 0 {
					left.Text = textFromWords(left.Words)
					out = append(out, left)
				}
			} else {
				out = append(out, left)
			}
		}
		if cue.End > end {
			right := cue
			right.Start = end
			if len(cue.Words) > 0 {
				right.Words = wordsWithinRange(cue.Words, right.Start, right.End)
				if len(right.Words) == 0 {
					continue
				}
				right.Text = textFromWords(right.Words)
			}
			out = append(out, right)
		}
	}
	for _, cue := range replacement {
		cue.Start = max(start, cue.Start)
		cue.End = min(end, cue.End)
		if cue.End > cue.Start {
			out = append(out, cue)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

func wordsWithinRange(words []captions.Word, start, end float64) []captions.Word {
	var kept []captions.Word
	for _, word := range words {
		word.Text = strings.TrimSpace(word.Text)
		if word.Text == "" || math.IsNaN(word.Start) || math.IsNaN(word.End) ||
			math.IsInf(word.Start, 0) || math.IsInf(word.End, 0) ||
			word.End <= word.Start || word.Start < start || word.End > end {
			continue
		}
		kept = append(kept, word)
	}
	return kept
}

func textFromWords(words []captions.Word) string {
	parts := make([]string, 0, len(words))
	for _, word := range words {
		if text := strings.TrimSpace(word.Text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " ")
}
