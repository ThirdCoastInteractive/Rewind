package wordalign

import (
	"context"
	"errors"
	"math"
	"net"
	"slices"
	"strings"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

type Measurer interface {
	Measure(context.Context, alignment.Request, int64) ([]alignment.Word, error)
}

// measureOmissions only inserts missing flagged occurrences. Keep the
// confirmed words as anchors and require two agreeing reads of the phrase.
func measureOmissions(ctx context.Context, m Measurer, tr *Transcript, index int, opt censor.Options) ([]alignment.Word, error) {
	cue := tr.Cues[index]
	fields := strings.Fields(cue.Text)
	if !cueHasValidWord(cue) || len(fields) <= len(cue.Words) {
		return nil, nil
	}
	matched, ok := storedWordIndexes(cue.Words, fields)
	if !ok || len(matched) != len(cue.Words) {
		return nil, nil
	}
	var targets []int
	words := make([]alignment.Word, len(fields))
	for i, field := range fields {
		words[i] = alignment.Word{Text: field, Untimed: true}
		if _, stored := matched[i]; !stored && tokenFlagged(field, opt) {
			targets = append(targets, i)
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}
	first, last := neighborBounds(tr.Cues, index, 2.5)
	phrase := censor.RichCue{Start: tr.Cues[first].Start, End: tr.Cues[last].End}
	var parts []string
	prefix := 0
	for j := first; j <= last; j++ {
		if j == index {
			prefix = len(phrase.Words)
		}
		parts = append(parts, tr.Cues[j].Text)
		for _, text := range strings.Fields(tr.Cues[j].Text) {
			phrase.Words = append(phrase.Words, censor.RichWord{Text: text})
		}
	}
	phrase.Text = strings.Join(parts, " ")
	read, err := measureWindows(ctx, m, tr.Path, tr.Lang, phrase, [2]int64{150_000, 500_000}, true)
	if err != nil {
		return nil, err
	}
	for _, i := range targets {
		w, ok := read[prefix+i]
		if !ok || w.Untimed {
			return nil, nil
		}
		w.Text, w.SourceMeasured = fields[i], true
		words[i] = w
	}
	return words, nil
}

func unconfirmedWords(cue censor.RichCue) map[int]alignment.Word {
	result := make(map[int]alignment.Word, len(cue.Words))
	for i, w := range cue.Words {
		result[i] = alignment.Word{Text: w.Text, Untimed: true}
	}
	return result
}

// MeasureWords checks the same phrase against two independently extracted
// windows. Matching token positions must agree on both edges to within 100 ms.
// The map is keyed by the stored token index so text and other metadata survive.
func MeasureWords(ctx context.Context, client Measurer, path, lang string, cue censor.RichCue) (map[int]alignment.Word, error) {
	return measureWords(ctx, client, path, lang, cue, [2]int64{0, 450_000})
}

// Give both recordings a little context on either side of a suspected pause.
var longWordPads = [2]int64{200_000, 500_000}

type cueNeighbors struct {
	Before, After *censor.RichCue
}

func neighborsFor(cues []censor.RichCue, index int) cueNeighbors {
	first, last := neighborBounds(cues, index, 2.5)
	// The asynchronous preview worker only needs this immutable sentence,
	// not the editable word slice or a pointer into the caller's timeline.
	sentence := func(c censor.RichCue) *censor.RichCue {
		return &censor.RichCue{Start: c.Start, End: c.End, Text: c.Text}
	}
	var n cueNeighbors
	if first < index {
		n.Before = sentence(cues[first])
	}
	if last > index {
		n.After = sentence(cues[last])
	}
	return n
}

// Neighboring phrases distinguish repeated utterances. Only reconsider
// disputed words, and only carry back placements inside the original cue.
func measureLongWords(ctx context.Context, client Measurer, path, lang string, cue censor.RichCue, long []int, n cueNeighbors) (map[int]alignment.Word, error) {
	return measureTargets(ctx, client, path, lang, cue, long, nil, n)
}

func measureTargets(ctx context.Context, client Measurer, path, lang string, cue censor.RichCue, long, recheck []int, n cueNeighbors) (map[int]alignment.Word, error) {
	pads := longWordPads
	if len(recheck) > 0 {
		pads = [2]int64{120_000, 500_000}
	}
	patches, err := measureWindows(ctx, client, path, lang, cue, pads, len(recheck) > 0)
	if err != nil || (n.Before == nil && n.After == nil) {
		return patches, err
	}
	measured := applyPlaybackMeasurements(cue, patches, long, recheck)
	var disputed []int
	for _, i := range slices.Concat(long, recheck) {
		if !measured.Words[i].SourceMeasured {
			disputed = append(disputed, i)
		}
	}
	if len(disputed) == 0 {
		return patches, nil
	}
	// Only the target words have stored timing evidence. Neighbors supply
	// text and audio context, including when they have no word array.
	phrase := cue
	phrase.Words = append([]censor.RichWord(nil), cue.Words...)
	prefix := 0
	if n.Before != nil {
		words := strings.Fields(n.Before.Text)
		prefix = len(words)
		begin := make([]censor.RichWord, prefix)
		for i, t := range words {
			begin[i].Text = t
		}
		phrase.Words = append(begin, phrase.Words...)
		phrase.Start, phrase.Text = n.Before.Start, n.Before.Text+" "+phrase.Text
	}
	if n.After != nil {
		for _, t := range strings.Fields(n.After.Text) {
			phrase.Words = append(phrase.Words, censor.RichWord{Text: t})
		}
		phrase.End, phrase.Text = n.After.End, phrase.Text+" "+n.After.Text
	}
	contextWords, err := measureWindows(ctx, client, path, lang, phrase, pads, len(recheck) > 0)
	if err != nil {
		return nil, err
	}
	for _, i := range disputed {
		w, ok := contextWords[prefix+i]
		if ok && !w.Untimed && float64(w.StartUS)/1e6 >= cue.Start && float64(w.EndUS)/1e6 <= cue.End {
			patches[i] = w
		}
	}
	return patches, nil
}

func measureWords(ctx context.Context, client Measurer, path, lang string, cue censor.RichCue, pads [2]int64) (map[int]alignment.Word, error) {
	return measureWindows(ctx, client, path, lang, cue, pads, false)
}

func measureWindows(ctx context.Context, client Measurer, path, lang string, cue censor.RichCue, pads [2]int64, coverBoth bool) (map[int]alignment.Word, error) {
	if len(cue.Words) == 0 || cue.End <= cue.Start || strings.TrimSpace(cue.Text) == "" {
		return unconfirmedWords(cue), nil
	}
	req := alignment.Request{AudioPath: path, Language: lang, Text: cue.Text,
		StartUS: int64(math.Round(cue.Start * 1e6)), EndUS: int64(math.Round(cue.End * 1e6))}
	windows := [2][]alignment.Word{}
	for i, pad := range pads {
		measured, err := client.Measure(ctx, req, pad)
		if err != nil {
			var transport net.Error
			if ctx.Err() != nil || errors.As(err, &transport) || strings.Contains(err.Error(), "service returned HTTP") || strings.Contains(err.Error(), "missing_model") || strings.Contains(err.Error(), "source_outside_downloads") || strings.Contains(err.Error(), "service state \"error\"") {
				return nil, err
			}
			// An incomplete measurement cannot identify this occurrence.
			return unconfirmedWords(cue), nil
		}
		windows[i] = measured
	}
	if len(windows[0]) != len(windows[1]) {
		return unconfirmedWords(cue), nil
	}
	// The aligner returns spoken tokens. A stored punctuation-only token
	// or a missing occurrence must never shift the index of the next swear.
	var spoken []censor.RichWord
	var storedIndexes []int
	for i, w := range cue.Words {
		if w.Text == "" {
			w.Text = w.Word
		}
		if wordKey(w.Text) != "" {
			spoken = append(spoken, w)
			storedIndexes = append(storedIndexes, i)
		}
	}
	surfaces := make([]string, len(windows[0]))
	for j, w := range windows[0] {
		surfaces[j] = w.Text
		if wordKey(w.Text) != wordKey(windows[1][j].Text) {
			return unconfirmedWords(cue), nil
		}
	}
	matched, ok := storedWordIndexes(spoken, surfaces)
	if !ok {
		return unconfirmedWords(cue), nil
	}
	patches := unconfirmedWords(cue)
	for j, k := range matched {
		i, stored := storedIndexes[k], spoken[k]
		a, b := windows[0][j], windows[1][j]
		if a.Untimed || b.Untimed || a.Score == nil || b.Score == nil || !(*a.Score >= .45 && *a.Score <= 1 && *b.Score >= .45 && *b.Score <= 1) ||
			math.Abs(float64(a.StartUS-b.StartUS)) > 100_000 || math.Abs(float64(a.EndUS-b.EndUS)) > 100_000 ||
			a.StartUS < req.StartUS || a.EndUS > req.EndUS || a.EndUS <= a.StartUS || a.EndUS-a.StartUS > censor.WordMaxDur*1e6 ||
			b.StartUS < req.StartUS || b.EndUS > req.EndUS || b.EndUS <= b.StartUS || b.EndUS-b.StartUS > censor.WordMaxDur*1e6 {
			continue
		}
		if coverBoth {
			// Keep both measured edges, then let the normal cut mapper add
			// the project's configured pad exactly once.
			a.StartUS = min(a.StartUS, b.StartUS)
			a.EndUS = max(a.EndUS, b.EndUS)
			if a.EndUS-a.StartUS > censor.WordMaxDur*1e6 {
				continue
			}
		} else if !censor.NeedsSourceCheck(stored) && stored.Start != nil && stored.End != nil && math.Abs(*stored.Start-float64(a.StartUS)/1e6) < .04 && math.Abs(*stored.End-float64(a.EndUS)/1e6) < .04 {
			delete(patches, i)
			continue
		}
		patches[i] = a
	}
	return patches, nil
}
