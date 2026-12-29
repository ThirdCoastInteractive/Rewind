package wordalign

import (
	"context"
	"math"
	"strings"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

// Only the unresolved English tokens reach the optional speech recognizer.
// It returns acoustic measurements, never replacement transcript text.
func (t measureTask) recoverSpeech(ctx context.Context, client alignment.Client, patches map[int]alignment.Word) error {
	return t.speechPass(ctx, client, patches, false, false)
}

// A close repeat across consecutive speakers may need separate stems.
// Require both neighboring anchors and a single target within this cue.
func (t measureTask) overlappingTurn(i int) bool {
	words := t.cue.Words
	if i <= 0 || i+1 >= len(words) || words[i].Start == nil {
		return false
	}
	key := wordKey(words[i].Text)
	if key == "" || wordKey(words[i-1].Text) == "" || wordKey(words[i+1].Text) == "" {
		return false
	}
	for j, other := range words {
		if j != i && wordKey(other.Text) == key {
			return false
		}
	}
	at := *words[i].Start
	for _, other := range []*censor.RichCue{t.neighbors.Before, t.neighbors.After} {
		if other == nil || other.End < at-1.5 || other.Start > at+1.5 {
			continue
		}
		for _, field := range strings.Fields(other.Text) {
			if wordKey(field) == key {
				return true
			}
		}
	}
	return false
}

// A second chance for isolated disagreement, never for an ambiguous
// repeated word. Context constrains recognition, not the returned span.
func (t measureTask) recoverPairedWord(ctx context.Context, client alignment.Client, patches map[int]alignment.Word) error {
	if t.source.lang != "en" && !strings.HasPrefix(t.source.lang, "en-") {
		return nil
	}
	words := t.cue.Words
	for _, i := range t.unresolved(patches) {
		word := wordKey(words[i].Text)
		if len(word) < 2 || alignment.TokenCount(word) != 1 || words[i].Start == nil || !censor.WordValid(words[i], t.cue.Start, t.cue.End) {
			continue
		}
		copies := 0
		for _, other := range words {
			if wordKey(other.Text) == word {
				copies++
			}
		}
		if copies != 1 {
			continue
		}
		var before, after string
		if i > 0 {
			before = wordKey(words[i-1].Text)
		}
		if i+1 < len(words) {
			after = wordKey(words[i+1].Text)
		}
		if len(words) == 1 {
			before, after = t.singleWordContext()
		}
		if before == "" && after == "" {
			continue
		}
		w, ok, err := client.RecoverWithContext(ctx, t.source.path, word, before, after, *words[i].Start, alignment.SpeechOptions{PairedWord: true, Dialogue: t.overlappingTurn(i)})
		if err != nil {
			return err
		}
		if !ok || w.SpeechContext == nil || math.Abs(float64(w.StartUS)/1e6-*words[i].Start) > .75 {
			continue
		}
		shared := before != "" && before == w.SpeechContext[1] || after != "" && after == w.SpeechContext[2]
		if shared && speechFits(t.cue, i, w) && !t.neighborConflict(word, w) {
			patches[i] = w
		}
	}
	return nil
}

func (t measureTask) speechPass(ctx context.Context, client alignment.Client, patches map[int]alignment.Word, closeReads, upgrade bool) error {
	if t.source.lang != "en" && !strings.HasPrefix(t.source.lang, "en-") {
		return nil
	}
	words := t.cue.Words
	token := func(i int) string {
		if i < 0 || i >= len(words) {
			return ""
		}
		return wordKey(words[i].Text)
	}
	for _, i := range t.unresolved(patches) {
		key := token(i)
		if len(key) < 2 || alignment.TokenCount(key) != 1 {
			continue
		}
		if len(words) == 1 {
			before, after := t.singleWordContext()
			if before == "" && after == "" {
				continue
			}
			at := (t.cue.Start + t.cue.End) / 2
			w, ok, err := client.RecoverWithContext(ctx, t.source.path, key, before, after, at, alignment.SpeechOptions{CloseReads: closeReads})
			if err != nil {
				return err
			}
			if ok && t.singleWordFits(w) {
				patches[i] = w
			}
			continue
		}
		unique := true
		for j := range words {
			if i != j && token(j) == key {
				unique = false
				break
			}
		}
		opt := alignment.SpeechOptions{CloseReads: closeReads, Repeat: !unique, PronunciationOnly: upgrade}
		if !unique && (!closeReads || !distinctPhrase(words, i)) {
			if !closeReads || i != len(words)-1 || token(i-1) == "" || words[i].Start == nil {
				continue
			}
			// At a caption boundary there may be no right anchor. Every
			// other copy must already have independent acoustic evidence.
			got := applyPlaybackMeasurements(t.cue, patches, t.long, t.recheck)
			for j, other := range got.Words[:i] {
				if token(j) != key {
					continue
				}
				if !other.SourceMeasured || !censor.WordValid(other, got.Start, got.End) || *other.End >= *words[i].Start-.5 {
					opt.PriorEnd = 0
					break
				}
				opt.PriorEnd = max(opt.PriorEnd, *other.End)
			}
			if opt.PriorEnd == 0 {
				continue
			}
		}
		if upgrade && opt.PriorEnd == 0 && (key != "fucking" || token(i-1) == "" || token(i+1) == "") {
			continue
		}
		at := (t.cue.Start + t.cue.End) / 2
		if words[i].Start != nil && *words[i].Start >= t.cue.Start-.25 && *words[i].Start <= t.cue.End+.25 {
			at = *words[i].Start
		} else if t.cue.End-t.cue.Start > 3 {
			continue
		}
		dialogue := strings.Count(t.cue.Text, "- ") >= 2 || strings.Contains(t.cue.Text, "? ")
		opt.Dialogue = closeReads && dialogue && !upgrade
		w, ok, err := client.RecoverWithContext(ctx, t.source.path, key, token(i-1), token(i+1), at, opt)
		if err != nil {
			return err
		}
		if ok && speechFits(t.cue, i, w) && !t.neighborConflict(key, w) {
			patches[i] = w
		}
	}
	return nil
}

func distinctPhrase(words []censor.RichWord, i int) bool {
	if i == 0 || i+1 >= len(words) || words[i].Start == nil {
		return false
	}
	key := func(j int) string { return wordKey(words[j].Text) }
	if key(i-1) == "" || key(i+1) == "" || key(i-1) == key(i) || key(i+1) == key(i) {
		return false
	}
	for j := range words {
		if j == i || key(j) != key(i) {
			continue
		}
		if words[j].Start == nil || math.Abs(*words[j].Start-*words[i].Start) <= 1 {
			return false
		}
		if j > 0 && j+1 < len(words) && key(j-1) == key(i-1) && key(j+1) == key(i+1) {
			return false
		}
	}
	return true
}

func (t measureTask) neighborConflict(key string, w alignment.Word) bool {
	start, end := float64(w.StartUS)/1e6, float64(w.EndUS)/1e6
	for _, other := range []*censor.RichCue{t.neighbors.Before, t.neighbors.After} {
		if other == nil || other.End+.25 < start || other.Start-.25 > end {
			continue
		}
		for _, token := range strings.Fields(other.Text) {
			if wordKey(token) == key {
				return true
			}
		}
	}
	return false
}

// A stale caption edge or an out-of-order timestamp needs stronger evidence
// than an ordinary placement. Both decodes must agree on a contiguous phrase.
// A whole prefix can be displaced during crosstalk only when both
// independently separated voices supply the same three preceding words.
func speechFits(cue censor.RichCue, i int, w alignment.Word) bool {
	start, end := float64(w.StartUS)/1e6, float64(w.EndUS)/1e6
	if !w.SourceMeasured || end <= start || start < 0 {
		return false
	}
	if overlapsCue(cue, start, end) && fitsWordOrder(cue, i, start, end) {
		return true
	}
	if w.SpeechContext == nil || start < cue.Start-1 || end > cue.End+1 ||
		!censor.WordValid(censor.RichWord{Text: w.Text, Start: &start, End: &end, SourceMeasured: true}, cue.Start, cue.End) {
		return false
	}
	matches := func(index, slot int) bool {
		return index >= 0 && index < len(cue.Words) && w.SpeechContext[slot] != "" &&
			wordKey(cue.Words[index].Text) == w.SpeechContext[slot]
	}
	left, right := matches(i-1, 1), matches(i+1, 2)
	phrase := left && right || left && matches(i-2, 0) || right && matches(i+2, 3)
	// At sentence edges the second anchor may be absent. Allow an
	// intact two-word caption or a small ordered shift beside a full word.
	if !phrase {
		if start >= cue.End+.25 || end <= cue.Start-.25 {
			return false
		}
		complete := len(cue.Words) == 2 && (left || right)
		edge := i == 0 && right && len(w.SpeechContext[2]) >= 3 ||
			i == len(cue.Words)-1 && left && len(w.SpeechContext[1]) >= 3
		old := cue.Words[i].Start
		if !complete && !(edge && old != nil && math.Abs(start-*old) <= .5 && fitsWordOrder(cue, i, start, end)) {
			return false
		}
	}
	if w.Text != wordKey(cue.Words[i].Text) {
		return false
	}
	isolated := w.IsolatedPrefix != nil && i >= 3 && left && matches(i-2, 0) &&
		wordKey(cue.Words[i-3].Text) == w.IsolatedPrefix[0] && end <= cue.Start
	// Two speakers can share a caption. The first turn's final token may
	// itself have been misheard. Require both separated reads to agree on
	// the whole prefix and a following word before crossing native times.
	turn := w.Separated && i >= 3 && matches(i-2, 0) && left && w.SpeechContext[2] != "" &&
		cue.Words[i-3].Text == "-" && i+2 < len(cue.Words) && cue.Words[i+2].Text == "-" &&
		cue.Words[i].Start != nil && math.Abs(start-*cue.Words[i].Start) <= .75 && end <= cue.End+.6
	for j, other := range cue.Words {
		if j == i || !censor.WordValid(other, cue.Start, cue.End) {
			continue
		}
		if j < i && end <= *other.Start || j > i && start >= *other.End {
			if other.SourceMeasured || !(j == i-1 && left || j == i+1 && right || isolated && j >= i-3 && j < i || turn && j > i) {
				return false
			}
		}
	}
	return true
}

func overlapsCue(cue censor.RichCue, start, end float64) bool {
	return start < cue.End && end > cue.Start && start >= cue.Start-.25 && end <= cue.End+.25
}

func (t measureTask) unresolved(patches map[int]alignment.Word) []int {
	if len(t.recheck) == 0 {
		return nil
	}
	cue := applyPlaybackMeasurements(t.cue, patches, t.long, t.recheck)
	var missing []int
	for _, i := range t.recheck {
		if !cue.Words[i].SourceMeasured {
			missing = append(missing, i)
		}
	}
	return missing
}

// When the full caption and its neighbors disagree, isolate a short phrase.
// Only accept an unambiguous occurrence with independent evidence for at
// least one nearby word. Never use the failed word's own time as an anchor.
func (t measureTask) recoverPhrase(ctx context.Context, client Measurer, patches map[int]alignment.Word, missing []int) error {
	for _, i := range missing {
		if err := ctx.Err(); err != nil {
			return err
		}
		phrase, target, ok := focusedPhrase(t.cue, i)
		if !ok {
			continue
		}
		measured, err := measureWindows(ctx, client, t.source.path, t.source.lang, phrase, [2]int64{40_000, 280_000}, true)
		if err != nil {
			return err
		}
		w, ok := measured[target]
		if !ok || w.Untimed || w.EndUS-w.StartUS < 60_000 || w.EndUS-w.StartUS > 1_000_000 {
			continue
		}
		if !fitsWordOrder(t.cue, i, float64(w.StartUS)/1e6, float64(w.EndUS)/1e6) {
			continue
		}
		for j, anchor := range phrase.Words {
			if j == target || !censor.WordValid(anchor, phrase.Start, phrase.End) {
				continue
			}
			a, found := measured[j]
			if !found || a.Untimed || math.Abs(float64(a.StartUS)/1e6-*anchor.Start) > .25 || math.Abs(float64(a.EndUS)/1e6-*anchor.End) > .25 {
				continue
			}
			if (j < target && a.EndUS <= w.StartUS) || (j > target && a.StartUS >= w.EndUS) {
				patches[i] = w
				break
			}
		}
	}
	return nil
}

func focusedPhrase(c censor.RichCue, index int) (censor.RichCue, int, bool) {
	no := censor.RichCue{}
	key := wordKey(c.Words[index].Text)
	if key == "" || len(c.Words) < 2 || alignment.TokenCount(key) != 1 {
		return no, 0, false
	}
	for j, w := range c.Words {
		if j != index && wordKey(w.Text) == key {
			return no, 0, false
		}
	}
	lo, hi := max(0, index-2), min(len(c.Words), index+3)
	start, end := c.Start, c.End
	if lo > 0 && censor.WordValid(c.Words[lo], start, end) {
		start = max(start, *c.Words[lo].Start-.12)
	}
	if hi < len(c.Words) && censor.WordValid(c.Words[hi-1], start, end) {
		end = min(end, *c.Words[hi-1].End+.12)
	}
	if end-start < .2 || end-start > 8 {
		return no, 0, false
	}
	words := c.Words[lo:hi]
	fields := make([]string, len(words))
	hasAnchor := false
	for j, w := range words {
		fields[j] = strings.TrimSpace(w.Text)
		if alignment.TokenCount(fields[j]) != 1 {
			return no, 0, false
		}
		if lo+j != index && censor.WordValid(w, start, end) {
			hasAnchor = true
		}
	}
	return censor.RichCue{Text: strings.Join(fields, " "), Words: words, Start: start, End: end}, index - lo, hasAnchor
}
