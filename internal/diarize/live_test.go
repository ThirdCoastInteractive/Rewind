package diarize

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"
)

func TestLiveCoverageCatchupSurvivesRestart(t *testing.T) {
	var state LiveState
	for i, want := range []float64{450, 300, 600, 150, 0} {
		through := 605.0
		if i >= 2 {
			through = 756
		}
		start, end, ok := state.Next(through)
		if !ok || start != want || end != want+LiveSeconds {
			t.Fatalf("step %d got %v %v %t", i, start, end, ok)
		}
		// Silence must be marked complete too, otherwise the next call repeats it.
		state.Merge(nil, nil, VoiceEmbeddingsResponse{}, start, start, end)
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		state = LiveState{}
		if err = json.Unmarshal(raw, &state); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, ok := state.Next(899.99); ok || !reflect.DeepEqual(state.Coverage, [][2]float64{{0, 750}}) {
		t.Fatalf("bad checkpoint: %#v", state)
	}
	for _, invalid := range []float64{-2, 0, math.NaN(), math.Inf(1)} {
		if _, _, ok := state.Next(invalid); ok {
			t.Errorf("queued invalid duration %v", invalid)
		}
	}
}

func TestLiveVoiceContinuityAcrossReversedLabelsAndSilentGap(t *testing.T) {
	var state LiveState
	voices := VoiceEmbeddingsResponse{Fingerprint: "same", Embeddings: []VoiceEmbedding{
		{Speaker: "speaker_0", Vector: []float64{1, 0}},
		{Speaker: "speaker_1", Vector: []float64{0, 1}},
	}}
	first := []Turn{{Start: 15, End: 40, Speaker: "speaker_0"}, {Start: 90, End: 172, Speaker: "speaker_1"}}
	got := state.Merge(nil, first, voices, 135, 150, 300)
	if got[0].Start != 150 || got[1].End != 300 || got[1].Speaker != "speaker_1" {
		t.Fatal(got)
	}
	// Earlier window overlaps a known speaker on the right. A second
	// speaker does not talk there and must use embedding continuity.
	older := []Turn{{Start: 1, End: 4, Speaker: "speaker_0"}, {Start: 148, End: 160, Speaker: "speaker_1"}}
	got = state.Merge(got, older, VoiceEmbeddingsResponse{Fingerprint: "same", Embeddings: []VoiceEmbedding{{Speaker: "speaker_0", Vector: []float64{0, 1}}}}, 0, 0, 150)
	if len(got) != 4 || got[0].Speaker != "speaker_1" || got[1].Speaker != "speaker_0" || got[1].End != 150 {
		t.Fatal(got)
	}
	// A future slot joins using overlap on its left.
	got = state.Merge(got, []Turn{{Start: 4, End: 20, Speaker: "speaker_0"}, {Start: 16, End: 21, Speaker: "speaker_1", Pooled: true}}, VoiceEmbeddingsResponse{}, 285, 300, 450)
	if len(got) != 6 || got[4].Start != 300 || got[4].Speaker != "speaker_1" || !got[5].Pooled || got[5].Speaker != "speaker_19" {
		t.Fatal(got)
	}
	if err := ValidateTurns(got); err != nil {
		t.Fatal(err)
	}
}

func TestLiveAmbiguousVoiceDoesNotRelabelEarlierTurns(t *testing.T) {
	state := LiveState{VoiceModel: "recipe", Centroids: map[string][]float64{"speaker_0": {1, 0}, "speaker_1": {1, 0}}}
	previous := []Turn{{Start: 1, End: 8, Speaker: "speaker_0"}, {Start: 2, End: 5, Speaker: "speaker_1"}}
	voices := VoiceEmbeddingsResponse{Fingerprint: "recipe", Embeddings: []VoiceEmbedding{{Speaker: "speaker_1", Vector: []float64{1, 0}}}}
	got := state.Merge(previous, []Turn{{Start: 32, End: 36, Speaker: "speaker_1"}}, voices, 135, 150, 300)
	if got[2].Speaker != "speaker_2" || !reflect.DeepEqual(previous, got[:2]) {
		t.Fatal(got)
	}
}

func TestBriefUnlinkedVoicesLeaveRoomForALateHost(t *testing.T) {
	var state LiveState
	var turns []Turn
	for i := 0; i < 32; i++ {
		start := float64(i * LiveSeconds)
		turns = state.Merge(turns, []Turn{{Start: 20, End: 21, Speaker: "speaker_0"}}, VoiceEmbeddingsResponse{}, start, start, start+LiveSeconds)
	}
	if !turns[len(turns)-1].Pooled {
		t.Fatal("unlinked replies must be pooled")
	}
	start := float64(32 * LiveSeconds)
	voices := VoiceEmbeddingsResponse{Fingerprint: "voice", Embeddings: []VoiceEmbedding{{Speaker: "speaker_0", Vector: []float64{1, 0}}}}
	turns = state.Merge(turns, []Turn{{Start: 20, End: 95, Speaker: "speaker_0"}}, voices, start, start, start+LiveSeconds)
	if turns[len(turns)-1].Pooled {
		t.Fatal("no evidence label left for late host")
	}
}
