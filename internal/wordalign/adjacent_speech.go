package wordalign

import (
	"strings"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

// A caption break can isolate a word from its spoken phrase. Request an
// unprompted read with the adjacent context only for a contiguous boundary.
func (t measureTask) singleWordContext() (string, string) {
	c := t.cue
	if len(c.Words) != 1 || len(t.recheck) != 1 || c.End <= c.Start || c.End-c.Start > 3 || wordKey(c.Text) != wordKey(c.Words[0].Text) {
		return "", ""
	}
	key := wordKey(c.Text)
	for _, n := range []*censor.RichCue{t.neighbors.Before, t.neighbors.After} {
		if n == nil || n.End < c.Start-1.5 || n.Start > c.End+1.5 {
			continue
		}
		for _, field := range strings.Fields(n.Text) {
			if wordKey(field) == key {
				return "", ""
			}
		}
	}
	edge := func(n *censor.RichCue, preceding bool) string {
		if n == nil {
			return ""
		}
		gap := n.Start - c.End
		if preceding {
			gap = c.Start - n.End
		}
		if gap < 0 || gap > .25 {
			return ""
		}
		fields := strings.Fields(n.Text)
		if len(fields) == 0 {
			return ""
		}
		i := 0
		if preceding {
			i = len(fields) - 1
		}
		anchor := wordKey(fields[i])
		if len(anchor) < 3 || anchor == key || alignment.TokenCount(anchor) != 1 {
			return ""
		}
		return anchor
	}
	return edge(t.neighbors.Before, true), edge(t.neighbors.After, false)
}

func (t measureTask) singleWordFits(w alignment.Word) bool {
	before, after := t.singleWordContext()
	if w.SpeechContext == nil || !w.SourceMeasured || w.Text != wordKey(t.cue.Text) {
		return false
	}
	// SpeechContext contains only words shared by the two source decodes.
	matched := before != "" && before == w.SpeechContext[1] || after != "" && after == w.SpeechContext[2]
	return matched && speechFits(t.cue, 0, w) && !t.neighborConflict(w.Text, w)
}
