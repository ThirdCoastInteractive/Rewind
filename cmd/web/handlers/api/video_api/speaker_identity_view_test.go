package video_api

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

func TestSpeakerIdentitySourceVerificationRequiresExactCurrentLocalSource(t *testing.T) {
	for _, tc := range []struct {
		name, stored, current, expected string
		want                            bool
	}{
		{"current source", "source-a", "source-a", "source-a", true},
		{"stale local media", "source-a", "source-b", "source-a", false},
		{"stale analysis", "source-a", "source-a", "source-b", false},
		{"source unavailable", "source-a", "", "source-a", false},
		{"unrecorded source", "", "source-a", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := speakerIdentitySourceVerified(tc.stored, tc.current, tc.expected); got != tc.want {
				t.Fatalf("speakerIdentitySourceVerified() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTranscriptSpeakerBadgesPreserveOverlappingAttribution(t *testing.T) {
	state := speakeridentity.State{
		Turns: []analysistimeline.Turn{
			{Start: 0, End: 2, Speaker: "speaker_0"},
			{Start: 1, End: 3, Speaker: "speaker_1"},
		},
		Identities: map[string]speakeridentity.Identity{
			"speaker_0": {Speaker: "speaker_0", DisplayName: "Avery"},
		},
	}
	cues := []components.TranscriptCue{{Start: 1, End: 3, Text: "A spoken line"}}
	got := transcriptSpeakerBadges(cues, state, nil)
	if len(got) != 1 || len(got[0].Speakers) != 2 {
		t.Fatalf("cue attribution = %#v; want both overlapping speakers", got)
	}
	if got[0].Speakers[0].Speaker != "speaker_0" || got[0].Speakers[0].DisplayName != "Avery" {
		t.Fatalf("mapped speaker badge = %#v", got[0].Speakers[0])
	}
	if got[0].Speakers[1].Speaker != "speaker_1" || got[0].Speakers[1].DisplayName != "" {
		t.Fatalf("unmapped speaker should retain its raw diarization label: %#v", got[0].Speakers[1])
	}
}

func TestTranscriptIdentityRefreshKeepsLargeTranscriptPaged(t *testing.T) {
	cues := make([]components.TranscriptCue, 6735)
	for i := range cues {
		cues[i] = components.TranscriptCue{
			Start: float64(i), End: float64(i) + 0.5, Text: "cue",
		}
	}
	turns := make([]analysistimeline.Turn, 12137)
	for i := range turns {
		start := float64(i) * 2.4
		turns[i] = analysistimeline.Turn{Start: start, End: start + 1, Speaker: "speaker_0"}
	}
	page := transcriptIdentityRefreshPage(cues, turns)
	if len(page.Cues) != transcriptPageSizeDefault || page.Cursor != transcriptPageSizeDefault || !page.HasMore {
		t.Fatalf("identity refresh page = len %d cursor %d has_more %v; want %d cues and another page", len(page.Cues), page.Cursor, page.HasMore, transcriptPageSizeDefault)
	}
	if page.Cues[0].Start != cues[0].Start || page.Cues[len(page.Cues)-1].Start != cues[transcriptPageSizeDefault-1].Start {
		t.Fatalf("identity refresh page spans %.1f..%.1f; want first %d cues", page.Cues[0].Start, page.Cues[len(page.Cues)-1].Start, transcriptPageSizeDefault)
	}
	if len(page.Turns) == 0 || len(page.Turns) >= len(turns) {
		t.Fatalf("identity refresh retained %d of %d turns; want only turns overlapping the rendered page", len(page.Turns), len(turns))
	}
	state := speakeridentity.State{
		Turns: page.Turns,
		Identities: map[string]speakeridentity.Identity{
			"speaker_0": {Speaker: "speaker_0", DisplayName: "Avery"},
		},
	}
	badged := transcriptSpeakerBadges(page.Cues, state, nil)
	if len(badged) != transcriptPageSizeDefault || len(badged[0].Speakers) == 0 || badged[0].Speakers[0].DisplayName != "Avery" {
		t.Fatalf("speaker attribution was not preserved on paged identity refresh: %#v", badged[0])
	}
}

func TestContextSpeakerBadgesUseOnlyIntersectingTurns(t *testing.T) {
	id := pgtype.UUID{}
	if err := id.Scan("11111111-1111-1111-1111-111111111111"); err != nil {
		t.Fatal(err)
	}
	otherID := pgtype.UUID{}
	if err := otherID.Scan("22222222-2222-2222-2222-222222222222"); err != nil {
		t.Fatal(err)
	}
	state := speakeridentity.State{
		Turns: []analysistimeline.Turn{
			{Start: 0, End: 2, Speaker: "speaker_0"},
			{Start: 1, End: 3, Speaker: "speaker_1"},
			{Start: 4, End: 4.5, Speaker: ""},
		},
		Identities: map[string]speakeridentity.Identity{
			"speaker_0": {Speaker: "speaker_0", DisplayName: "Avery"},
			"speaker_1": {Speaker: "speaker_1", DisplayName: "Morgan"},
		},
	}
	rows := []*db.ListContextWindowsForVideoRow{
		{ID: id, StartTs: 1.5, EndTs: 2.5, Title: "Two voices"},
		{ID: otherID, StartTs: 3, EndTs: 3.5, Title: "No measured speaker"},
		{StartTs: 4, EndTs: 5, Title: "Unidentified voice"},
	}
	chips := contextSpeakerBadges(rows, state, nil)
	if len(chips[id.String()]) != 2 {
		t.Fatalf("overlapping context badges = %#v", chips[id.String()])
	}
	if got := len(chips[otherID.String()]); got != 0 {
		t.Fatalf("context with no intersecting turns has %d badges", got)
	}
	if got := speakerRangeLabels(state.Turns, 4, 5); len(got) != 1 || got[0] != "anonymous" {
		t.Fatalf("anonymous turn labels = %#v", got)
	}
}

func TestContextSpeakerBadgesCarryStoredPersonColor(t *testing.T) {
	id := pgtype.UUID{}
	if err := id.Scan("11111111-1111-1111-1111-111111111111"); err != nil {
		t.Fatal(err)
	}
	state := speakeridentity.State{
		Turns: []analysistimeline.Turn{{Start: 0, End: 2, Speaker: "speaker_0"}},
		Identities: map[string]speakeridentity.Identity{
			"speaker_0": {Speaker: "speaker_0", DisplayName: "Avery", PersonID: "person-1"},
		},
	}
	rows := []*db.ListContextWindowsForVideoRow{{ID: id, StartTs: 0, EndTs: 2}}
	chips := contextSpeakerBadges(rows, state, map[string]string{"person-1": "#aabbcc"})
	got := chips[id.String()]
	if len(got) != 1 || got[0].Color != "#aabbcc" || got[0].DisplayName != "Avery" {
		t.Fatalf("stored color chips = %#v", got)
	}
	plain := contextSpeakerBadges(rows, state, nil)
	if len(plain[id.String()]) != 1 || plain[id.String()][0].Color != "" {
		t.Fatalf("nil colors = %#v", plain[id.String()])
	}
}
