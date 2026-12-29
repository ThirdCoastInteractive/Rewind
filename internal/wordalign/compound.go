package wordalign

import (
	"context"
	"slices"
	"strings"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

// MeasureRecognizedCompound preserves a stored word when fresh ASR spells it
// as two words. Its new interval must also be measured on both source windows.
func MeasureRecognizedCompound(ctx context.Context, client Measurer, path, lang string, cue censor.RichCue, index int, fresh []captions.Cue) (alignment.Word, bool, error) {
	var none alignment.Word
	if index < 0 || index >= len(cue.Words) {
		return none, false, nil
	}
	word := cue.Words[index]
	key := wordKey(word.Text)
	for i, w := range cue.Words {
		if i != index && wordKey(w.Text) == key {
			return none, false, nil
		}
	}
	var heardStart, heardEnd float64
	var parts []censor.RichWord
	for _, row := range fresh {
		for i := 1; i < len(row.Words); i++ {
			a, b := row.Words[i-1], row.Words[i]
			left, right := wordKey(a.Text), wordKey(b.Text)
			// Whisper's DTW estimates for adjacent words can overlap. They
			// suggest the spelling. Both acoustic measurements below still
			// have to place distinct, ordered words on the source.
			if left == "" || right == "" || left+right != key || a.Start < cue.Start || b.End > cue.End ||
				a.End <= a.Start || b.End <= b.Start || b.Start < a.Start || b.End <= a.End || b.Start-a.End > .25 {
				continue
			}
			if parts != nil {
				return none, false, nil
			}
			parts = []censor.RichWord{{Text: left}, {Text: right}}
			heardStart, heardEnd = a.Start, b.End
		}
	}
	if parts == nil {
		return none, false, nil
	}
	phrase := cue
	phrase.Words = slices.Replace(slices.Clone(cue.Words), index, index+1, parts...)
	tokens := make([]string, len(phrase.Words))
	for i, w := range phrase.Words {
		tokens[i] = w.Text
	}
	phrase.Text = strings.Join(tokens, " ")
	spans, err := measureWords(ctx, client, path, lang, phrase, longWordPads)
	if err != nil {
		return none, false, err
	}
	a, b := spans[index], spans[index+1]
	if a.Untimed || b.Untimed || a.EndUS <= a.StartUS || b.EndUS <= b.StartUS ||
		b.StartUS < a.EndUS || b.StartUS-a.EndUS > 250_000 || b.EndUS-a.StartUS > censor.WordMaxDur*1e6 {
		return none, false, nil
	}
	span := alignment.Word{Text: word.Text, StartUS: a.StartUS, EndUS: b.EndUS, SourceMeasured: true}
	start, end := float64(span.StartUS)/1e6, float64(span.EndUS)/1e6
	if start >= heardEnd || end <= heardStart || !overlapsStored(word, span) || !fitsWordOrder(cue, index, start, end) {
		return none, false, nil
	}
	return span, true, nil
}
