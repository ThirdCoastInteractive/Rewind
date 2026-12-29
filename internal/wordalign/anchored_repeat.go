package wordalign

import (
	"context"
	"math"
	"strings"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

// A repeated word can sit at the start or end of its caption. Identify
// only a unique trigram containing the intended occurrence. Never use
// ordinal position alone when the phrase itself repeats.
func repeatAnchors(c censor.RichCue, i int) (context [4]string, ok bool) {
	if i < 0 || i >= len(c.Words) || len(c.Words) < 3 || !censor.WordValid(c.Words[i], c.Start, c.End) {
		return context, false
	}
	key := wordKey(c.Words[i].Text)
	count := 0
	for _, other := range c.Words {
		if wordKey(other.Text) == key {
			count++
		}
	}
	if count < 2 || len(key) < 2 || alignment.TokenCount(key) != 1 {
		return context, false
	}
	first := max(0, min(i-1, len(c.Words)-3))
	var phrase [3]string
	otherWord := false
	for j := range phrase {
		text := wordKey(c.Words[first+j].Text)
		if text == "" || alignment.TokenCount(text) != 1 {
			return context, false
		}
		if text != key {
			otherWord = true
		}
		phrase[j] = text
		switch first + j - i {
		case -2:
			context[0] = text
		case -1:
			context[1] = text
		case 1:
			context[2] = text
		case 2:
			context[3] = text
		}
	}
	if !otherWord {
		return context, false
	}
	for j := 0; j+2 < len(c.Words); j++ {
		if j != first && wordKey(c.Words[j].Text) == phrase[0] && wordKey(c.Words[j+1].Text) == phrase[1] && wordKey(c.Words[j+2].Text) == phrase[2] {
			return context, false
		}
	}
	return context, true
}

func repeatPlacement(c censor.RichCue, i int, w alignment.Word, anchors [4]string) bool {
	if w.SpeechContext == nil || !w.SourceMeasured || c.Words[i].Start == nil || math.Abs(float64(w.StartUS)/1e6-*c.Words[i].Start) > .5 {
		return false
	}
	for slot, token := range anchors {
		if token != "" && w.SpeechContext[slot] != token {
			return false
		}
	}
	for j, other := range c.Words {
		if i == j || wordKey(other.Text) != w.Text {
			continue
		}
		// An adjacent copy serving as a context anchor must itself have
		// independent timing. Disjoint repetitions may use unique anchors.
		if !other.SourceMeasured && (j == i-1 || j == i+1) {
			return false
		}
		if other.SourceMeasured && (!censor.WordValid(other, c.Start, c.End) ||
			j < i && *other.End > float64(w.StartUS)/1e6 ||
			j > i && *other.Start < float64(w.EndUS)/1e6) {
			return false
		}
	}
	return speechFits(c, i, w)
}

// Two consecutive, identical two-word utterances can straddle the caption
// boundary. Measure both together. The intervening word must be independently
// confirmed and separate the two occurrences on both source windows.
func (t measureTask) repeatedPair(ctx context.Context, client Measurer) (alignment.Word, bool, error) {
	var none alignment.Word
	c := t.cue
	if len(c.Words) != 2 || len(t.recheck) != 1 || t.recheck[0] != 0 || !censor.WordValid(c.Words[0], c.Start, c.End) {
		return none, false, nil
	}
	first, second := wordKey(c.Words[0].Text), wordKey(c.Words[1].Text)
	if first == second || len(first) < 3 || len(second) < 3 || alignment.TokenCount(first) != 1 || alignment.TokenCount(second) != 1 {
		return none, false, nil
	}
	same := func(p *censor.RichCue) bool {
		if p == nil {
			return false
		}
		words := strings.Fields(p.Text)
		return len(words) == 2 && wordKey(words[0]) == first && wordKey(words[1]) == second
	}
	left, right := same(t.neighbors.Before), same(t.neighbors.After)
	if left == right {
		return none, false, nil
	}
	early, late, target := &c, t.neighbors.After, 0
	if left {
		early, late, target = t.neighbors.Before, &c, 2
	}
	if early.End != late.Start || late.End-early.Start > 10 {
		return none, false, nil
	}
	pair := censor.RichCue{Text: strings.Join([]string{first, second, first, second}, " "), Start: early.Start, End: late.End, Words: []censor.RichWord{{Text: first}, {Text: second}, {Text: first}, {Text: second}}}
	got, err := measureWindows(ctx, client, t.source.path, t.source.lang, pair, [2]int64{40_000, 280_000}, true)
	if err != nil {
		return none, false, err
	}
	for j := 0; j < 3; j++ {
		a, ok := got[j]
		if !ok || a.Untimed || a.EndUS-a.StartUS < 60_000 || j > 0 && a.StartUS < got[j-1].EndUS {
			return none, false, nil
		}
	}
	if got[1].EndUS > int64(math.Round(early.End*1e6)) || got[2].EndUS <= int64(math.Round(late.Start*1e6)) {
		return none, false, nil
	}
	w := got[target]
	w.SourceMeasured = true
	if math.Abs(float64(w.StartUS)/1e6-*c.Words[0].Start) > .25 || !speechFits(c, 0, w) {
		return none, false, nil
	}
	return w, true, nil
}

func (t measureTask) recoverAnchoredRepeats(ctx context.Context, client alignment.Client, patches map[int]alignment.Word) error {
	if t.source.lang != "en" && !strings.HasPrefix(t.source.lang, "en-") {
		return nil
	}
	for _, i := range t.unresolved(patches) {
		if i == 0 && len(t.cue.Words) == 2 {
			w, ok, err := t.repeatedPair(ctx, client)
			if err != nil {
				return err
			}
			if ok {
				patches[i] = w
			}
			continue
		}
		anchors, ok := repeatAnchors(t.cue, i)
		if !ok {
			continue
		}
		token := t.cue.Words[i]
		key := wordKey(token.Text)
		w, ok, err := client.RecoverWithContext(ctx, t.source.path, key, anchors[1], anchors[2], *token.Start, alignment.SpeechOptions{Repeat: true, PairedWord: true})
		if err != nil {
			return err
		}
		if !ok || t.neighborConflict(key, w) {
			continue
		}
		current := applyPlaybackMeasurements(t.cue, patches, t.long, t.recheck)
		if repeatPlacement(current, i, w, anchors) {
			patches[i] = w
		}
	}
	return nil
}
