package wordalign

import (
	"testing"
	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestSingleWordRequiresSharedAdjacentSpeech(t *testing.T) {
	task := measureTask{cue: censor.RichCue{Start: 3, End: 4, Text: "Fuck.", Words: []censor.RichWord{{Text: "Fuck"}}}, recheck: []int{0}, neighbors: cueNeighbors{Before: &censor.RichCue{Start: 1, End: 3, Text: "Holy"}}}
	w := alignment.Word{Text: "fuck", StartUS: 3300000, EndUS: 3600000, SourceMeasured: true, SpeechContext: &[4]string{"", "holy", "", ""}}
	if !task.singleWordFits(w) {
		t.Fatal("lost a contiguous phrase")
	}
	for _, text := range []string{"unrelated", "fuck holy", ""} {
		task.neighbors.Before.Text = text
		if task.singleWordFits(w) {
			t.Fatalf("accepted %q", text)
		}
	}
	task.neighbors.Before.Text = "Holy"
	task.neighbors.Before.End = 2
	if task.singleWordFits(w) {
		t.Fatal("accepted a pause")
	}
	task.neighbors.Before.End = 3
	w.SpeechContext = nil
	if task.singleWordFits(w) {
		t.Fatal("accepted no evidence")
	}
}
