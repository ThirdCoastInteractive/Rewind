package speakeridentity

import (
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCompleteWikiLinkDropsAOneSidedPair(t *testing.T) {
	tree, slug := CompleteWikiLink(" creator ", " mike-david ")
	if tree != "creator" || slug != "mike-david" {
		t.Fatalf("complete pair = %q/%q", tree, slug)
	}
	for _, pair := range [][2]string{{"creator", ""}, {"", "mike-david"}, {"  ", "  "}, {"creator", " "}} {
		tree, slug = CompleteWikiLink(pair[0], pair[1])
		if tree != "" || slug != "" {
			t.Fatalf("one-sided %q/%q stayed %q/%q", pair[0], pair[1], tree, slug)
		}
	}
}

func TestIdentityKeepsPersonID(t *testing.T) {
	var id pgtype.UUID
	if err := id.Scan("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	name := "Andy Warski"
	got, cleared := identityFromManualRow(&db.ListVideoSpeakerIdentitiesRow{
		Speaker: "speaker_0", DisplayName: "Troonski", PersonID: id, PersonName: &name,
	})
	if cleared || got.PersonID != id.String() || got.DisplayName != "Troonski" || got.CreatorName != "Andy Warski" {
		t.Fatalf("%#v cleared=%v", got, cleared)
	}
	auto := identityFromAutoRow(&db.ListValidVoiceAutoMatchesRow{
		Speaker: "speaker_1", PersonID: id, PersonName: "Andy Warski", DisplayName: "Troonski", Score: 0.9,
	})
	if auto.PersonID != id.String() || auto.DisplayName != "Andy Warski" {
		t.Fatalf("%#v", auto)
	}
}

func TestLabelFallsBackToAnonymousSpeaker(t *testing.T) {
	state := State{Identities: map[string]Identity{
		"speaker_0": {Speaker: "speaker_0", CreatorName: "Known Creator"},
	}}
	if got := state.Label("speaker_0"); got.DisplayName != "Known Creator" {
		t.Fatalf("confirmed link fallback = %q, want creator name", got.DisplayName)
	}
	if got := state.Label("speaker_1"); got.Speaker != "speaker_1" || got.DisplayName != "speaker_1" {
		t.Fatalf("anonymous label = %#v", got)
	}
}

func TestSpeakersInRangePreservesEveryOverlap(t *testing.T) {
	turns := []analysistimeline.Turn{
		{Start: 0, End: 4, Speaker: "speaker_b"},
		{Start: 1, End: 3, Speaker: "speaker_a"},
		{Start: 4, End: 6, Speaker: "speaker_c"},
		{Start: 2, End: 5, Speaker: "speaker_a"},
	}
	got := SpeakersInRange(turns, 2.5, 4.5)
	want := []string{"speaker_a", "speaker_b", "speaker_c"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SpeakersInRange() = %#v, want %#v", got, want)
	}
	if got := SpeakersInRange(turns, 5, 5); len(got) != 0 {
		t.Fatalf("empty range speakers = %#v", got)
	}
}

func TestAttributeSpeakersRetainsAmbiguousCandidates(t *testing.T) {
	cues := []analysistimeline.Cue{{ID: 1, Start: 0, End: 2, Text: "overlap"}}
	turns := []analysistimeline.Turn{
		{Start: 0, End: 1.4, Speaker: "speaker_a"},
		{Start: 0.6, End: 2, Speaker: "speaker_b"},
	}
	got := AttributeSpeakers(cues, turns)
	if len(got) != 1 || got[0].Speaker != "" || !reflect.DeepEqual(got[0].Speakers, []string{"speaker_a", "speaker_b"}) {
		t.Fatalf("ambiguous attribution = %#v", got)
	}
}
