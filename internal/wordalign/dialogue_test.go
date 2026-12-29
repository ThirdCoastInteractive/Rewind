package wordalign

import (
	"testing"
	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestSeparatedCaptionCrossingRequiresUnmeasuredTurn(t *testing.T) {
	c := censor.RichCue{Start: 5, End: 7}
	for _, s := range []string{"-", "I", "cannot", "wait", "forever", "-", "hello"} {
		a, b := 6., 6.2
		c.Words = append(c.Words, censor.RichWord{Text: s, Start: &a, End: &b})
	}
	w := alignment.Word{Text: "wait", StartUS: 6550000, EndUS: 7320000, SourceMeasured: true, SpeechContext: &[4]string{"i", "cannot", "today", ""}}
	if speechFits(c, 3, w) {
		t.Fatal("crossed native order on mixed speech")
	}
	w.Separated = true
	if !speechFits(c, 3, w) {
		t.Fatal("rejected isolated dialogue")
	}
	c.Words[6].SourceMeasured = true
	if speechFits(c, 3, w) {
		t.Fatal("moved past measured evidence")
	}
}

func TestDistinctPhraseRequiresUniqueContext(t *testing.T) {
	var words []censor.RichWord
	for i, s := range []string{"a", "test", "case", "a", "test", "case"} {
		at := float64(i)
		words = append(words, censor.RichWord{Text: s, Start: &at})
	}
	if distinctPhrase(words, 1) {
		t.Fatal("ambiguous repeated phrase")
	}
	words[5].Text = "word"
	if !distinctPhrase(words, 1) {
		t.Fatal("missed distinct anchors")
	}
}
