package stitch

import "testing"

func TestPrimarySpeakerMostOverlap(t *testing.T) {
	got := PrimarySpeakers([]CueLine{{Start: 0, End: 3, Text: "line"}}, []SpeakerTurn{
		{Start: 0, End: 2, Speaker: "A"},
		{Start: 0, End: 1, Speaker: "B"},
	})
	if len(got) != 1 {
		t.Fatalf("cues=%d", len(got))
	}
	cue := got[0]
	if cue.Text != "line" || cue.Start != 0 || cue.End != 3 || cue.PrimarySpeaker != "A" {
		t.Fatalf("cue %+v", cue)
	}
	if len(cue.AlsoSpeaking) != 1 || cue.AlsoSpeaking[0] != "B" {
		t.Fatalf("also_speaking %+v", cue.AlsoSpeaking)
	}
}

func TestPrimarySpeakerTieUsesEarlierTurn(t *testing.T) {
	got := PrimarySpeakers([]CueLine{{Start: 0, End: 4}}, []SpeakerTurn{
		{Start: 2, End: 4, Speaker: "B"},
		{Start: 0, End: 2, Speaker: "A"},
	})
	if len(got) != 1 || got[0].PrimarySpeaker != "A" || len(got[0].AlsoSpeaking) != 1 || got[0].AlsoSpeaking[0] != "B" {
		t.Fatalf("%+v", got)
	}
}

func TestPrimarySplitBySpeakerFlagsOverlap(t *testing.T) {
	got := SplitBySpeaker([]SpeakerTurn{
		{Start: 0, End: 4, Speaker: "A"},
		{Start: 2, End: 5, Speaker: "B"},
	}, nil, 0, 6)
	if len(got) != 2 {
		t.Fatalf("dropped a speaker: %+v", got)
	}
	by := map[string]SpokenSpan{}
	for _, span := range got {
		by[span.Speaker] = span
	}
	a, b := by["A"], by["B"]
	if !a.Overlap || !b.Overlap || a.PersonID != "" || b.PersonID != "" {
		t.Fatalf("overlap not flagged: %+v", got)
	}
	if a.Start != 0 || a.End != 4 || b.Start != 2 || b.End != 5 {
		t.Fatalf("times %+v", got)
	}
	none := SplitBySpeaker([]SpeakerTurn{{Start: 0, End: 1, Speaker: "A"}}, nil, 10, 12)
	if none == nil || len(none) != 0 {
		t.Fatalf("empty range %+v", none)
	}
}
