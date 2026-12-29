package main

import (
	"strings"
	"testing"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/analysistimeline"
)

func TestSpeakerPromptKeepsCueAndUnknownWords(t *testing.T) {
	c := analysistimeline.Cue{ID: 18, Start: 1, End: 3, Text: "Hi who me", Speakers: []string{"speaker_1", "speaker_2"}}
	prompt := func() string {
		return mlcore.FormatCueLine(mlcore.Cue{ID: c.ID, Start: c.Start, End: c.End, Text: c.Text, Speakers: c.Speakers, Spans: c.Spans})
	}
	if !strings.Contains(prompt(), "speaker=uncertain") || formatClipCue(c) != "[uncertain] Hi who me" {
		t.Fatal("ambiguous speaker", prompt(), formatClipCue(c))
	}
	c.Spans = []analysistimeline.SpeechSpan{{Text: "Hi", Speaker: "speaker_1"}, {Text: "who"}, {Text: "me", Speaker: "speaker_2"}}
	want := "[speaker_1] Hi [uncertain] who [speaker_2] me"
	if formatClipCue(c) != want || !strings.HasSuffix(prompt(), want) || !strings.HasPrefix(prompt(), "[c0018 ") {
		t.Fatal("lost cue or speaker spans", prompt(), formatClipCue(c))
	}
}
