package wordalign

import (
	"context"
	"math"
	"strings"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

// Continuations across a caption boundary can supply the only correct
// neighboring word. A speaker-change marker or a gap breaks the continuation.
func edgeAnchor(c censor.RichCue, n *censor.RichCue, preceding bool) string {
	if n == nil {
		return ""
	}
	gap := n.Start - c.End
	if preceding {
		gap = c.Start - n.End
	}
	fields := strings.Fields(n.Text)
	if gap < 0 || gap > .25 || len(fields) == 0 {
		return ""
	}
	pos := 0
	if preceding {
		pos = len(fields) - 1
	}
	key := wordKey(fields[pos])
	if alignment.TokenCount(key) != 1 {
		return ""
	}
	return key
}

func (t measureTask) edgeContext(i int) (string, string, bool) {
	c := t.cue
	if i < 0 || i >= len(c.Words) || !censor.WordValid(c.Words[i], c.Start, c.End) {
		return "", "", false
	}
	key := wordKey(c.Words[i].Text)
	if len(key) < 2 || alignment.TokenCount(key) != 1 {
		return "", "", false
	}
	for j, w := range c.Words {
		if i != j && wordKey(w.Text) == key {
			return "", "", false
		}
	}
	var left, right string
	if i == 0 {
		left = edgeAnchor(c, t.neighbors.Before, true)
	} else {
		left = wordKey(c.Words[i-1].Text)
	}
	if i+1 == len(c.Words) {
		right = edgeAnchor(c, t.neighbors.After, false)
	} else {
		right = wordKey(c.Words[i+1].Text)
	}
	// In a short interrupted turn Whisper can attach an auxiliary
	// to the pronoun where both unprompted reads hear only the stem.
	// Limit this to subject pronouns. Never change the disputed word.
	if i == 1 && len(c.Words) == 2 && c.End-c.Start <= 2 {
		switch left {
		case "she's", "she’s":
			left = "she"
		case "he's", "he’s":
			left = "he"
		}
	}
	if left == key || right == key || (left == "" && right == "") {
		return "", "", false
	}
	return left, right, true
}

// A repeated two-word phrase can span a cue boundary. Require all six
// tokens plus an existing verified placement for the first occurrence.
func (t measureTask) middleRepeat(i int, patches map[int]alignment.Word) (string, bool) {
	c, next := t.cue, t.neighbors.After
	if i < 2 || i != len(c.Words)-1 || next == nil || math.Abs(next.Start-c.End) > .05 ||
		!censor.WordValid(c.Words[i], c.Start, c.End) {
		return "", false
	}
	key, anchor := wordKey(c.Words[i].Text), wordKey(c.Words[i-1].Text)
	tail := strings.Fields(next.Text)
	if key == anchor || len(anchor) < 2 || wordKey(c.Words[i-2].Text) != key || len(tail) < 3 ||
		wordKey(tail[0]) != anchor || wordKey(tail[1]) != key || wordKey(tail[2]) != anchor ||
		(i >= 4 && wordKey(c.Words[i-4].Text) == key && wordKey(c.Words[i-3].Text) == anchor) ||
		(len(tail) > 3 && wordKey(tail[3]) == key) {
		return "", false
	}
	first := applyPlaybackMeasurements(c, patches, t.long, t.recheck).Words[i-2]
	if !first.SourceMeasured || first.End == nil || first.Start == nil ||
		*first.Start >= *c.Words[i].Start || *first.Start < *c.Words[i].Start-1.5 {
		return "", false
	}
	return anchor, true
}

func (t measureTask) recoverEdgeWords(ctx context.Context, client alignment.Client, patches map[int]alignment.Word) error {
	if t.source.lang != "en" && !strings.HasPrefix(t.source.lang, "en-") {
		return nil
	}
	for _, i := range t.unresolved(patches) {
		if anchor, triple := t.middleRepeat(i, patches); triple {
			word := t.cue.Words[i]
			key := wordKey(word.Text)
			w, ok, err := client.RecoverWithContext(ctx, t.source.path, key, anchor, anchor, *word.Start, alignment.SpeechOptions{EdgeWord: true, PairedWord: true, Repeat: true})
			if err != nil {
				return err
			}
			first := applyPlaybackMeasurements(t.cue, patches, t.long, t.recheck).Words[i-2]
			if ok && w.SourceMeasured && w.SpeechContext != nil && *w.SpeechContext == [4]string{key, anchor, anchor, key} &&
				float64(w.StartUS)/1e6 > *first.End && speechFits(t.cue, i, w) {
				patches[i] = w
			}
			continue
		}
		left, right, ok := t.edgeContext(i)
		if !ok {
			continue
		}
		word := t.cue.Words[i]
		key := wordKey(word.Text)
		w, ok, err := client.RecoverWithContext(ctx, t.source.path, key, left, right, *word.Start, alignment.SpeechOptions{EdgeWord: true})
		if err != nil {
			return err
		}
		if !ok || !w.SourceMeasured || w.Text != key || w.SpeechContext == nil || math.Abs(float64(w.StartUS)/1e6-*word.Start) > 1 {
			continue
		}
		shared := left != "" && w.SpeechContext[1] == left || right != "" && w.SpeechContext[2] == right
		if shared && speechFits(t.cue, i, w) && !t.neighborConflict(key, w) {
			patches[i] = w
		}
	}
	return nil
}
