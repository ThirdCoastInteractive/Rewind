package video_api

import (
	"testing"

	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
)

func TestColorTranscriptCuesUsesTheDominantTurn(t *testing.T) {
	cues := []components.TranscriptCue{
		{Start: 0, End: 5, Text: "hello"},
		{Start: 5, End: 6, Text: "overlap"},
	}
	turns := []analysistimeline.Turn{
		{Start: 0, End: 5, Speaker: "speaker_1"},
		{Start: 5, End: 5.5, Speaker: "speaker_0"},
		{Start: 5.5, End: 6, Speaker: "speaker_1"},
	}
	colored := colorTranscriptCues(cues, turns)
	if colored[0].SpeakerLabel != "speaker_1" || colored[0].SpeakerColor == "" {
		t.Fatalf("first cue %#v", colored[0])
	}
	if colored[1].SpeakerLabel != "" {
		t.Fatalf("ambiguous cue took a speaker: %#v", colored[1])
	}
}
