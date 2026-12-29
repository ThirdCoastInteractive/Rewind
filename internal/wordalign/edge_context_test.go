package wordalign

import (
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestSplitTripleRequiresPreviousMeasuredWord(t *testing.T) {
	start, end := 10.3, 10.5
	task := measureTask{cue: censor.RichCue{Start: 9, End: 10.7, Words: []censor.RichWord{
		{Text: "word"}, {Text: "it"}, {Text: "word", Start: &start, End: &end},
	}}, recheck: []int{0, 2}, neighbors: cueNeighbors{After: &censor.RichCue{Start: 10.7, End: 12, Text: "it word it now"}}}
	if _, ok := task.middleRepeat(2, nil); ok {
		t.Fatal("unconfirmed first word")
	}
	patches := map[int]alignment.Word{0: {StartUS: 9700000, EndUS: 9900000, Text: "word", SourceMeasured: true}}
	if a, ok := task.middleRepeat(2, patches); !ok || a != "it" {
		t.Fatal("did not identify the split triple")
	}
	task.neighbors.After.Text = "it word it word it"
	if _, ok := task.middleRepeat(2, patches); ok {
		t.Fatal("accepted a fourth copy")
	}
}

func TestEdgeAnchorUsesContiguousNeighbor(t *testing.T) {
	start, end := 10.1, 10.35
	task := measureTask{
		cue: censor.RichCue{Start: 10, End: 12, Words: []censor.RichWord{
			{Text: "word", Start: &start, End: &end}, {Text: "was"},
		}},
		neighbors: cueNeighbors{Before: &censor.RichCue{Start: 8, End: 10, Text: "what the"}},
	}
	left, right, ok := task.edgeContext(0)
	if !ok || left != "the" || right != "was" {
		t.Fatal(left, right, ok)
	}
	task.neighbors.Before.End = 9.4
	if a, _, _ := task.edgeContext(0); a != "" {
		t.Fatalf("bridged speech gap with %q", a)
	}
	task.neighbors.Before.End = 10
	task.neighbors.Before.Text = "another speaker >>"
	if a, _, _ := task.edgeContext(0); a != "" {
		t.Fatalf("bridged speaker change with %q", a)
	}
	task.cue.Words[1].Text = "word"
	if _, _, ok := task.edgeContext(0); ok {
		t.Fatal("repeated target must remain ambiguous")
	}
}

func TestShortTurnPronounAnchorPreservesSource(t *testing.T) {
	start, end := 10.2, 10.6
	task := measureTask{cue: censor.RichCue{Start: 10, End: 11, Words: []censor.RichWord{
		{Text: "She's"}, {Text: "word.", Start: &start, End: &end},
	}}}
	if left, _, ok := task.edgeContext(1); !ok || left != "she" || task.cue.Words[0].Text != "She's" {
		t.Fatal("missing pronoun stem or source caption modified")
	}
	task.cue.Words[0].Text = "Manny's"
	if left, _, _ := task.edgeContext(1); left != "manny's" {
		t.Fatal("stripped a proper name")
	}
}
