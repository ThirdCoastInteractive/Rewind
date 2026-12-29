package voicematch

import (
	"github.com/jackc/pgx/v5/pgtype"
	"testing"

	"thirdcoast.systems/rewind/internal/analysistimeline"
)

func TestClipSpeakerSamplesUsesRequestedRangeAndNonoverlap(t *testing.T) {
	turns := []analysistimeline.Turn{
		{Start: 0, End: 20, Speaker: "speaker_1"},
		{Start: 20.6, End: 40.6, Speaker: "speaker_1"},
		{Start: 41.2, End: 61.2, Speaker: "speaker_1"},
		{Start: 61.8, End: 81.8, Speaker: "speaker_1"},
		{Start: 82.4, End: 102.4, Speaker: "speaker_1"},
		{Start: 10, End: 50, Speaker: "speaker_2"},
	}
	got := ClipSpeakerSamples(turns, "speaker_1", 10, 90)
	if len(got) < 4 {
		t.Fatalf("expected at least four selected samples, got %#v", got)
	}
	total := 0.0
	for i, span := range got {
		if span.Start < 10 || span.End > 90 || span.End-span.Start > SpeakerReelMaxSeconds {
			t.Fatalf("span outside selected range: %+v", span)
		}
		if span.Start < 50 && span.End > 10 {
			t.Fatalf("overlapping speech leaked into the enrollment: %+v", span)
		}
		if i > 0 && got[i-1].End+SpeakerReelGapSeconds > span.Start {
			t.Fatalf("samples overlap or violate gap: %+v %+v", got[i-1], span)
		}
		total += span.End - span.Start
	}
	if total < MinimumEnrollmentSpeechSeconds {
		t.Fatalf("expected clean >=30 sec, got %.2f from %#v", total, got)
	}
}

func TestValidEnrollmentRangeRequiresCleanThresholdAndFiniteBounds(t *testing.T) {
	spans := []SpeakerReelSnippet{{Start: 0, End: 8}, {Start: 9, End: 17}, {Start: 18, End: 26}, {Start: 27, End: 35}}
	if !validEnrollmentRange(0, 40, spans) {
		t.Fatal("expected valid 32-second enrollment")
	}
	if validEnrollmentRange(0, 40, spans[:3]) {
		t.Fatal("three 8-second clips must not meet the 30-second threshold")
	}
	if validEnrollmentRange(0, 40, []SpeakerReelSnippet{{Start: 0, End: 40}}) {
		t.Fatal("one sample must not meet sample-count minimum")
	}
	if validEnrollmentRange(0, 0, spans) {
		t.Fatal("empty range must be rejected")
	}
}

func TestPickSpeakerReelKeepsEarlierDisjointShorterSample(t *testing.T) {
	turns := []analysistimeline.Turn{
		{Start: 0, End: 4, Speaker: "speaker_0"},
		{Start: 20, End: 28, Speaker: "speaker_0"},
	}
	got := PickSpeakerReel(turns, "speaker_0", 10, nil)
	if len(got) != 2 || got[0].Start != 0 || got[1].Start != 20 {
		t.Fatalf("selected snippets=%+v, want both disjoint spans in chronological order", got)
	}
}

func TestRangeEmbeddingsTrainOnlyTheirReference(t *testing.T) {
	rangeID := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	got := matchingTargetEmbeddings([]Embedding{
		{Speaker: "speaker_0", SampleCount: 5, SpeechSeconds: 35},
		{Speaker: "speaker_0", ReferenceID: rangeID, SampleCount: 5, SpeechSeconds: 35},
	})
	if len(got["speaker_0"]) != 1 || got["speaker_0"][0].ReferenceID.Valid {
		t.Fatalf("matching target embeddings=%+v; ranged reference embeddings must be excluded", got)
	}
}
