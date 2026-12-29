package wordalign

import (
	"testing"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestSpokenDigitAndSplitContractionAnchors(t *testing.T) {
	start, end := 5., 5.3
	task := measureTask{
		cue: censor.RichCue{Start: 4.5, End: 6, Words: []censor.RichWord{
			{Text: "FF"}, {Text: "word", Start: &start, End: &end}, {Text: "7."},
		}},
		neighbors: cueNeighbors{Before: &censor.RichCue{Start: 3, End: 4.5, Text: "because you"}},
	}
	if a, b := task.stemAnchors(1); a != "" || b != "seven" {
		t.Fatal(a, b)
	}
	task.cue.Words[0].Text = "'re"
	task.cue.Words[2].Text = "And"
	if a, b := task.stemAnchors(1); a != "you're" || b != "" {
		t.Fatal(a, b)
	}
	task.neighbors.Before.End = 4.
	if a, b := task.stemAnchors(1); a != "" || b != "" {
		t.Fatal("bridged a gap", a, b)
	}
	task.cue.Words[2].Text = "77"
	if a, b := task.stemAnchors(1); a != "" || b != "" {
		t.Fatal("ambiguous number", a, b)
	}
	task.cue.Words[0].Text = ">>"
	task.cue.Words[2].Text = "warm."
	if a, b := task.stemAnchors(1); a != "" || b != "warm" {
		t.Fatal("missing spoken anchor after a turn marker", a, b)
	}
	task.cue.Words[2].Text = "word"
	if a, b := task.stemAnchors(1); a != "" || b != "" {
		t.Fatal("a repeated word cannot anchor itself", a, b)
	}
}
