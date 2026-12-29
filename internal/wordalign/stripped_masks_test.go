package wordalign

import (
	"strings"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestStrippedMasksRequireFreshMeasurement(t *testing.T) {
	opt := censorOn()
	opt.Allow = "fk, fking"
	opt.Normalize()
	for _, tt := range []struct {
		text, tokens string
		index        int
	}{
		{"What the f**k up lame?", "What the fk up lame", 2},
		{"fix my sh** f**king lame.", "fix my sh fking lame", 3},
	} {
		c := censor.RichCue{Start: 0, End: 3, Text: tt.text}
		for i, word := range strings.Fields(tt.tokens) {
			s := float64(i) * .4
			e := s + .3
			c.Words = append(c.Words, censor.RichWord{Text: word, Start: &s, End: &e})
		}
		out := restoreStrippedMasks(c, opt)
		if !strings.Contains(out.Words[tt.index].Text, "**") || out.Words[tt.index].Start != nil || out.Words[tt.index].SourceMeasured || !censor.CueNeedsAlignment(out, opt) {
			t.Fatalf("missing fresh check: %+v", out)
		}
		if targets := censor.PlaybackCensorWords(out, opt); len(targets) != 1 || targets[0] != tt.index {
			t.Fatalf("wrong target %v", targets)
		}
		if c.Words[tt.index].Start == nil || strings.Contains(c.Words[tt.index].Text, "*") || c.Text != out.Text {
			t.Fatal("changed source")
		}
		c.Words[0].Text = "other"
		if restoreStrippedMasks(c, opt).Words[tt.index].Start == nil {
			t.Fatal("assumed position after mismatched token")
		}
	}
}
