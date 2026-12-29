package video_api

import (
	"strings"
	"testing"

	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

func TestTranscriptIndexSeparatesOnlyVerifiedAudio(t *testing.T) {
	state := speakeridentity.State{
		Turns:      []analysistimeline.Turn{{Speaker: "voice_1", Start: 1, End: 4, Separated: []analysistimeline.SeparatedWord{{At: 1.2, Text: "Wait"}}}, {Speaker: "voice_2", Start: 1, End: 4, Separated: []analysistimeline.SeparatedWord{{At: 1.4, Text: "Why"}}}},
		Identities: map[string]speakeridentity.Identity{"voice_1": {DisplayName: "Andy"}, "voice_2": {DisplayName: "PPP"}},
	}
	cues := []components.TranscriptCue{{Start: 1, End: 3, Text: "source"}}
	rows := buildTranscriptIndex(cues, state, true, "succeeded", nil)
	if len(rows) != 1 || rows[0].Text != "source" || len(rows[0].Concurrent) != 2 || rows[0].Key != "" {
		t.Fatalf("incorrect concurrent attribution: %+v", rows)
	}
	if rows := buildTranscriptIndex(cues, state, false, "stale", nil); len(rows[0].Concurrent) != 0 {
		t.Fatal("stale separated words leaked")
	}
}

func TestTranscriptIndexIncludesCuesOutsideTheFirstPage(t *testing.T) {
	const n = 500
	if n <= transcriptPageSizeMax {
		t.Fatal("fixture must be larger than one rendered page")
	}
	cues := testTranscriptCues(n)
	state := speakeridentity.State{
		Turns: []analysistimeline.Turn{{Start: 0, End: 2, Speaker: "speaker_0"}},
		Identities: map[string]speakeridentity.Identity{
			"speaker_0": {Speaker: "speaker_0", DisplayName: "Avery"},
		},
	}
	rows := buildTranscriptIndex(cues, state, true, "succeeded", nil)
	if len(rows) != n {
		t.Fatalf("index length = %d, want %d", len(rows), n)
	}
	if rows[0].Text != "0" || rows[0].Speaker != "Avery" || rows[0].Key != "speaker_0" || !strings.HasPrefix(rows[0].Color, "#") {
		t.Fatalf("first row = %+v", rows[0])
	}
	last := rows[n-1]
	if last.Text != "499" || last.Start != 499 || last.Speaker != "" {
		t.Fatalf("last row = %+v", last)
	}
	if cues[0].PrimarySpeaker != "" {
		t.Fatal("index assignment mutated the caller's cue")
	}
}

func TestTranscriptIndexKeepsTextWhenSpeakersAreMissing(t *testing.T) {
	cues := []components.TranscriptCue{{Start: 4, End: 6, Text: "later line"}}
	rows := buildTranscriptIndex(cues, speakeridentity.State{}, false, "missing", nil)
	if len(rows) != 1 || rows[0].Text != "later line" || rows[0].Speaker != "" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestTranscriptIndexUsesStoredPersonColor(t *testing.T) {
	cues := []components.TranscriptCue{{Start: 0, End: 2, Text: "hello"}}
	state := speakeridentity.State{
		Turns: []analysistimeline.Turn{{Start: 0, End: 2, Speaker: "speaker_0"}},
		Identities: map[string]speakeridentity.Identity{
			"speaker_0": {Speaker: "speaker_0", DisplayName: "Avery", PersonID: "person-1"},
		},
	}
	swatch := components.SpeakerSwatch("speaker_0")
	rows := buildTranscriptIndex(cues, state, true, "succeeded", map[string]string{"person-1": "#aabbcc"})
	if len(rows) != 1 || rows[0].Speaker != "Avery" || rows[0].Color != "#aabbcc" {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Color == swatch {
		t.Fatalf("stored color matched the hashed swatch %s", swatch)
	}
	unsafe := buildTranscriptIndex(cues, state, true, "succeeded", map[string]string{"person-1": "red"})
	if len(unsafe) != 1 || unsafe[0].Color != swatch || unsafe[0].Color == "red" || unsafe[0].Color == "" {
		t.Fatalf("unsafe color = %+v", unsafe)
	}
	plain := buildTranscriptIndex(cues, state, true, "succeeded", nil)
	if len(plain) != 1 || !strings.HasPrefix(plain[0].Color, "#") || plain[0].Color != swatch {
		t.Fatalf("nil colors = %+v", plain)
	}
}
