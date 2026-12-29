package main

import (
	"reflect"
	"testing"

	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/voicematch"
)

func TestVoiceTurnsForReferenceUsesOnlyItsSelectedSpans(t *testing.T) {
	turns := []diarize.Turn{
		{Start: 10, End: 20, Speaker: "speaker_0"},
		{Start: 30, End: 40, Speaker: "speaker_0"},
		{Start: 50, End: 60, Speaker: "speaker_1"},
	}
	first := voiceTurnsForReference(turns, "speaker_0", []voicematch.SpeakerReelSnippet{{Start: 12, End: 18}})
	second := voiceTurnsForReference(turns, "speaker_0", []voicematch.SpeakerReelSnippet{{Start: 32, End: 38}})
	if !reflect.DeepEqual(first, []diarize.Turn{{Start: 12, End: 18, Speaker: "speaker_0"}}) {
		t.Fatalf("first range got %#v", first)
	}
	if !reflect.DeepEqual(second, []diarize.Turn{{Start: 32, End: 38, Speaker: "speaker_0"}}) {
		t.Fatalf("second range got %#v", second)
	}
	if reflect.DeepEqual(first, second) {
		t.Fatal("distinct references received the same turn window")
	}
}

func TestVoiceTurnsForReferenceRetainsOverlappingSpeakersAsExclusionEvidence(t *testing.T) {
	turns := []diarize.Turn{
		{Start: 10, End: 20, Speaker: "speaker_0"},
		{Start: 9, End: 13, Speaker: "speaker_1"},
		{Start: 16, End: 23, Speaker: "speaker_2"},
		{Start: 30, End: 40, Speaker: "speaker_1"},
	}
	want := []diarize.Turn{
		{Start: 12, End: 18, Speaker: "speaker_0"},
		{Start: 12, End: 13, Speaker: "speaker_1"},
		{Start: 16, End: 18, Speaker: "speaker_2"},
	}
	got := voiceTurnsForReference(turns, "speaker_0", []voicematch.SpeakerReelSnippet{{Start: 12, End: 18}, {Start: 31, End: 37}})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("selected turn evidence = %#v, want %#v", got, want)
	}
}

func TestVoiceReferenceRetainsPooledFlag(t *testing.T) {
	turns := []diarize.Turn{{Speaker: "speaker_0", Start: 0, End: 12, Pooled: true}}
	got := voiceTurnsForReference(turns, "speaker_0", []voicematch.SpeakerReelSnippet{{Start: 2, End: 9}})
	if len(got) != 1 || !got[0].Pooled || got[0].Start != 2 || got[0].End != 9 {
		t.Fatalf("lost pooled flag: %+v", got)
	}
}
