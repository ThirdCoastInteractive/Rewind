package wordalign

import (
	"slices"
	"strings"

	"thirdcoast.systems/rewind/pkg/censor"
)

// Some timing tracks strip asterisks during tokenization. Restore the cue
// spelling only for measurement, never treating a shortened token as evidence.
// A different count or even one unrelated substitution breaks the mapping.
func restoreStrippedMasks(c censor.RichCue, opt censor.Options) censor.RichCue {
	if !strings.Contains(c.Text, "*") || len(c.Words) == 0 {
		return c
	}
	fields := strings.Fields(c.Text)
	if len(fields) != len(c.Words) {
		return c
	}
	var restore []int
	for i, text := range fields {
		key := wordKey(c.Words[i].Text)
		if key == "" || c.Words[i].SourceMeasured && key != wordKey(text) {
			return c
		}
		if key == wordKey(text) {
			continue
		}
		if !strings.Contains(text, "*") || wordKey(strings.ReplaceAll(text, "*", "")) != key {
			return c
		}
		if _, substitutions := prepareCensorAlignmentText(text, opt); len(substitutions) == 1 {
			restore = append(restore, i)
		}
	}
	if len(restore) != 0 {
		c.Words = slices.Clone(c.Words)
		for _, i := range restore {
			c.Words[i] = censor.RichWord{Text: fields[i], Word: fields[i]}
		}
	}
	return c
}
