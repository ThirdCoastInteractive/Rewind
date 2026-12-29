package diarize

import "testing"

func TestClampTurnsCutsTheOverhangAndDropsTurnsAfterTheFile(t *testing.T) {
	duration := int32(28505)
	got := ClampTurns([]Turn{{Start: 28488.86, End: 28505.19, Speaker: "speaker_3"}, {Start: 28506, End: 28507, Speaker: "speaker_1"}}, &duration)
	if len(got) != 1 || got[0].End != 28505 || got[0].Speaker != "speaker_3" {
		t.Fatalf("clamped = %#v", got)
	}
	if ClampTurns([]Turn{{Start: 1, End: 2, Speaker: "speaker_0"}}, nil)[0].End != 2 {
		t.Fatal("nil duration changed the turn")
	}
}
