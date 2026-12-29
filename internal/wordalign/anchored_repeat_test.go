package wordalign

import (
	"context"
	"testing"
	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

type pairMeasurement struct {
	weak  bool
	shift int64
}

func (p pairMeasurement) Measure(_ context.Context, _ alignment.Request, pad int64) ([]alignment.Word, error) {
	shift := int64(0)
	if pad > 100000 {
		shift = p.shift
	}
	high, anchor := .78, .74
	if p.weak {
		anchor = .4
	}
	return []alignment.Word{
		{Text: "sample", StartUS: 2983000, EndUS: 4126000, Score: &high},
		{Text: "alert", StartUS: 4246000, EndUS: 5470000, Score: &anchor},
		{Text: "sample", StartUS: 5951000 + shift, EndUS: 7395000, Score: &high},
		{Text: "alert", StartUS: 7500000, EndUS: 8500000, Score: &high},
	}, nil
}

func TestAnchoredRepeatAcrossCues(t *testing.T) {
	a, b := 6., 7.28
	tsk := measureTask{source: &SourceMeasurements{lang: "en"}, recheck: []int{0}, cue: censor.RichCue{
		Start: 6, End: 9, Text: "Sample alert!", Words: []censor.RichWord{{Text: "Sample", Start: &a, End: &b}, {Text: "alert!"}},
	}, neighbors: cueNeighbors{Before: &censor.RichCue{Start: 2, End: 6, Text: "Sample alert!"}}}
	got, ok, err := tsk.repeatedPair(context.Background(), pairMeasurement{shift: 20000})
	if err != nil || !ok || got.StartUS != 5951000 || got.EndUS != 7395000 || !got.SourceMeasured {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, m := range []pairMeasurement{{weak: true}, {shift: 130000}} {
		if _, ok, _ := tsk.repeatedPair(context.Background(), m); ok {
			t.Fatal("trusted disagreement")
		}
	}
	tsk.neighbors.Before.Text = "another phrase"
	if _, ok, _ := tsk.repeatedPair(context.Background(), pairMeasurement{}); ok {
		t.Fatal("trusted unrelated caption")
	}
}

func TestAnchoredRepeatNeedsItsOwnOrderedPlacement(t *testing.T) {
	cue := censor.RichCue{Start: 2, End: 5}
	for i, s := range []string{"are", "you", "really", "really"} {
		a := 2 + float64(i)*.5
		b := a + .4
		cue.Words = append(cue.Words, censor.RichWord{Text: s, Start: &a, End: &b})
	}
	want, ok := repeatAnchors(cue, 3)
	if !ok || want != [4]string{"you", "really", "", ""} {
		t.Fatal(want)
	}
	observed := want
	word := alignment.Word{Text: "really", StartUS: 3510000, EndUS: 3890000, SourceMeasured: true, SpeechContext: &observed}
	if repeatPlacement(cue, 3, word, want) {
		t.Fatal("accepted unverified adjacent copy")
	}
	cue.Words[2].SourceMeasured = true
	if !repeatPlacement(cue, 3, word, want) {
		t.Fatal("rejected two distinct measured copies")
	}
	word.StartUS = 3330000
	if repeatPlacement(cue, 3, word, want) {
		t.Fatal("accepted overlapping copies")
	}
	word.StartUS = 3510000
	observed[0] = "another"
	if repeatPlacement(cue, 3, word, want) {
		t.Fatal("accepted conflicting anchor")
	}
	cue.Words = append(cue.Words, cue.Words...)
	if _, ok := repeatAnchors(cue, 7); ok {
		t.Fatal("used duplicated phrase")
	}
}
