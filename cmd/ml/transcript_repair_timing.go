package main

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"unicode"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

type phrasePosition struct{ cue, word int }

// An exact three-word phrase must occur once in each transcript. Punctuation
// and case can change when a new Whisper pass splits a sentence differently.
func uniqueTimedPhrases(cues []captions.Cue, start, end float64) map[[3]string]phrasePosition {
	found := make(map[[3]string]phrasePosition)
	for ci, cue := range cues {
		if cue.End <= start || cue.Start >= end {
			continue
		}
		var phrase [3]string
		for wi, word := range cue.Words {
			token := strings.ToLower(strings.TrimFunc(word.Text, func(r rune) bool {
				return unicode.IsPunct(r) || unicode.IsSpace(r)
			}))
			if !(start <= word.Start && word.Start < word.End && word.End <= end) {
				token = ""
			}
			phrase = [3]string{phrase[1], phrase[2], token}
			if phrase[0] == "" || phrase[1] == "" || phrase[2] == "" {
				continue
			}
			pos := phrasePosition{ci, wi - 2}
			if _, exists := found[phrase]; exists {
				pos.cue = -1
			}
			found[phrase] = pos
		}
	}
	return found
}

// A spelling split can trip the erased-flag guard even when both models
// heard the compound. Keep the saved spelling and measure its two parts.
func retimeSplitFlags(ctx context.Context, path, lang string, raw []byte, saved, fresh []captions.Cue, start, end float64, options []censor.Options) ([]byte, int, error) {
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, 0, err
	}
	options = append([]censor.Options{censor.TranscriptRepairOptions()}, options...)
	client := alignment.FromEnv()
	count := 0
	for i, original := range saved {
		if original.Start < start || original.End > end {
			continue
		}
		var cue censor.RichCue
		if err := json.Unmarshal(rows[i], &cue); err != nil {
			return nil, 0, err
		}
		spans := map[int]alignment.Word{}
		seen := map[int]bool{}
		for _, opt := range options {
			for _, index := range censor.LongCensorWords(cue, opt) {
				if seen[index] {
					continue
				}
				seen[index] = true
				span, ok, err := wordalign.MeasureRecognizedCompound(ctx, client, path, lang, cue, index, fresh)
				if err != nil {
					return nil, 0, err
				}
				if ok {
					spans[index] = span
				}
			}
		}
		if len(spans) > 0 {
			updated, n, err := wordalign.PatchCompatibleWordSpans(rows[i], spans)
			if err != nil {
				return nil, 0, err
			}
			rows[i] = updated
			count += n
		}
	}
	if count == 0 {
		return raw, 0, nil
	}
	updated, err := json.Marshal(rows)
	return updated, count, err
}

// A rejected transcription can still supply timings for words both passes
// heard in the same place. Keep the saved text, cue bounds and metadata.
func retimeMatchingWords(raw []byte, saved, fresh []captions.Cue, start, end float64) ([]byte, int, error) {
	before, after := uniqueTimedPhrases(saved, start, end), uniqueTimedPhrases(fresh, start, end)
	matches := make(map[phrasePosition]phrasePosition)
	ambiguous := make(map[int]bool)
	for phrase, old := range before {
		next, ok := after[phrase]
		if !ok || old.cue < 0 || next.cue < 0 {
			continue
		}
		cue := saved[old.cue]
		a, b := cue.Words[old.word:old.word+3], fresh[next.cue].Words[next.word:next.word+3]
		if b[0].Start < cue.Start || b[2].End > cue.End || b[2].End <= a[0].Start || a[2].End <= b[0].Start {
			continue
		}
		for i := range a {
			key := phrasePosition{old.cue, old.word + i}
			value := phrasePosition{next.cue, next.word + i}
			if prior, exists := matches[key]; exists && prior != value {
				// Overlapping phrases mapped the same saved word to different speech.
				ambiguous[old.cue] = true
				break
			}
			matches[key] = value
		}
	}
	var cues []json.RawMessage
	if err := json.Unmarshal(raw, &cues); err != nil {
		return nil, 0, err
	}
	count := 0
	for ci, cue := range saved {
		if cue.End <= start || cue.Start >= end || ambiguous[ci] {
			continue
		}
		spans := make(map[int]alignment.Word)
		var last phrasePosition
		haveLast := false
		for wi, word := range cue.Words {
			pos, ok := matches[phrasePosition{ci, wi}]
			if !ok {
				continue
			}
			if haveLast && (pos.cue < last.cue || pos.cue == last.cue && pos.word <= last.word) {
				spans = nil
				break
			}
			last, haveLast = pos, true
			w := fresh[pos.cue].Words[pos.word]
			// This transcript was rejected. Matching text alone cannot validate
			// a replacement time that spans a pause, or override a source check.
			if word.SourceMeasured || w.End-w.Start > captions.LongWordSeconds {
				continue
			}
			if w.Start < cue.Start || w.End > cue.End || word.Start == w.Start && word.End == w.End {
				continue
			}
			spans[wi] = alignment.Word{Text: word.Text, StartUS: int64(math.Round(w.Start * 1e6)), EndUS: int64(math.Round(w.End * 1e6))}
		}
		if len(spans) > 0 {
			updated, n, err := wordalign.PatchCompatibleWordSpans(cues[ci], spans)
			if err != nil {
				return nil, 0, err
			}
			cues[ci] = updated
			count += n
		}
	}
	if count == 0 {
		return nil, 0, nil
	}
	updated, err := json.Marshal(cues)
	return updated, count, err
}
