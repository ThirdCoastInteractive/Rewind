package voicematch

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
)

func TestReferenceConflictRequiresIndependentSupport(t *testing.T) {
	id := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	s := make(referenceScores)
	s.record(id, "first", .94)
	s.record(id, "first", .95)
	s.record(id, "first", .80)
	check := func(want bool, reason string, total, supporting int) {
		t.Helper()
		support := s.counts(id)
		candidates := []candidateScore{{profileID: id, score: .95, support: support}}
		if _, ok := chooseMatch(candidates); ok != want {
			t.Fatalf("auto match = %v, support %+v", ok, support)
		}
		d := describeDecision("speaker_0", candidates, nil)
		if d.Reason != reason || len(d.Candidates) != 1 || d.Candidates[0].References != total || d.Candidates[0].SupportingReferences != supporting {
			t.Fatalf("bad evidence %+v", d)
		}
		r, err := DecideRelabel(RelabelFacts{VideoFound: true, SpeakerFound: true, EmbeddingReady: true,
			Scores: []personScore{{personID: "one", profileID: id, score: .95, support: support}}})
		if err != nil || r.Stored != want || (!want && r.Reason != "conflicting voice references") {
			t.Fatalf("relabel %+v error %v", r, err)
		}
	}
	check(true, "accepted", 1, 1)
	s.record(id, "second", .60)
	check(false, "conflicting_references", 2, 1)
	s.record(id, "third", minimumScore)
	check(true, "accepted", 3, 2)
}

func TestConflictingReferenceDoesNotPromoteARunnerUp(t *testing.T) {
	a := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	b := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	scores := []candidateScore{
		{profileID: a, score: .99, support: referenceSupport{total: 2, supporting: 1}},
		{profileID: b, score: .86},
	}
	if _, ok := chooseMatch(scores); ok {
		t.Fatal("a conflicted winner should leave the speaker unassigned")
	}
	scores[0].rejected = true
	if _, ok := chooseMatch(scores); ok {
		t.Fatal("a conflicting, rejected voice still counts against the margin")
	}
}

func TestReviewSnippetsExcludeConcurrentSpeakers(t *testing.T) {
	turns := []analysistimeline.Turn{
		{Speaker: "speaker_0", Start: 0, End: 12},
		{Speaker: "speaker_0", Start: 3, End: 9},
		{Speaker: "speaker_1", Start: 2, End: 6},
	}
	clips := reviewSnippets(turns, "speaker_0")
	if len(clips) != 2 || clips[0] != (ReviewSnippet{Start: 0, End: 2}) || clips[1] != (ReviewSnippet{Start: 6, End: 12}) {
		t.Fatalf("overlap or duplicated speech in preview %+v", clips)
	}
	if clips := reviewSnippets(turns, "speaker_1"); len(clips) != 0 {
		t.Fatalf("entirely overlapped speaker should not produce a solo preview %+v", clips)
	}
}
