package wordalign

import (
	"context"
	"math"
	"strings"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

// Only normalize an anchor. The target word is never spelled differently.
func spokenDigit(s string) string {
	if len(s) != 1 || s[0] < '0' || s[0] > '9' {
		return ""
	}
	return [...]string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"}[s[0]-'0']
}

// A caption can split "you" and "'re" across its boundary. Only join
// exact split contractions at contiguous edges, never across a speaker tag.
func (t measureTask) stemAnchors(i int) (string, string) {
	c := t.cue
	if i < 0 || i >= len(c.Words) || !censor.WordValid(c.Words[i], c.Start, c.End) {
		return "", ""
	}
	key := wordKey(c.Words[i].Text)
	if len(key) < 2 || alignment.TokenCount(key) != 1 {
		return "", ""
	}
	for j, w := range c.Words {
		if j != i && wordKey(w.Text) == key {
			return "", ""
		}
	}
	var before, after string
	// A turn marker has no spoken text. Keep the next word as the
	// sole anchor only for a short, explicitly tagged two-word turn.
	if i == 1 && len(c.Words) == 3 && c.Words[0].Text == ">>" && c.End-c.Start <= 3 {
		anchor := wordKey(c.Words[2].Text)
		if len(anchor) >= 3 && anchor != key && alignment.TokenCount(anchor) == 1 && spokenDigit(anchor) == "" {
			return "", anchor
		}
	}
	if i+1 < len(c.Words) {
		after = spokenDigit(wordKey(c.Words[i+1].Text))
	}
	if i > 0 {
		before = spokenDigit(wordKey(c.Words[i-1].Text))
	}
	if i == 1 && t.neighbors.Before != nil && math.Abs(t.neighbors.Before.End-c.Start) <= .05 {
		part := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(c.Words[0].Text), "’", "'"))
		prefix := edgeAnchor(c, t.neighbors.Before, true)
		if part == "'re" && (prefix == "you" || prefix == "we" || prefix == "they") {
			before = prefix + part
		}
	}
	return before, after
}

func (t measureTask) recoverEdgeStems(ctx context.Context, client alignment.Client, patches map[int]alignment.Word) error {
	if t.source.lang != "en" && !strings.HasPrefix(t.source.lang, "en-") {
		return nil
	}
	for _, i := range t.unresolved(patches) {
		before, after := t.stemAnchors(i)
		if before == "" && after == "" {
			continue
		}
		token := t.cue.Words[i]
		key := wordKey(token.Text)
		tagged := i == 1 && t.cue.Words[0].Text == ">>"
		w, ok, err := client.RecoverWithContext(ctx, t.source.path, key, before, after, *token.Start, alignment.SpeechOptions{EdgeWord: true, Dialogue: true, CloseReads: tagged})
		if err != nil {
			return err
		}
		if !ok || !w.SourceMeasured || !w.Separated || w.Text != key || w.SpeechContext == nil ||
			math.Abs(float64(w.StartUS)/1e6-*token.Start) > .75 ||
			(before != "" && before != w.SpeechContext[1]) || (after != "" && after != w.SpeechContext[2]) {
			continue
		}
		if speechFits(t.cue, i, w) && !t.neighborConflict(key, w) {
			patches[i] = w
		}
	}
	return nil
}
