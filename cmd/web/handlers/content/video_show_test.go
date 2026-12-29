package content

import (
	"testing"

	"thirdcoast.systems/rewind/internal/showattr"
)

func TestParseVideoShowEpisodeStrictly(t *testing.T) {
	for _, raw := range []string{"12junk", "2.5", "-1", "2147483648"} {
		if _, err := parseVideoShowEpisode(raw); err == nil {
			t.Errorf("parseVideoShowEpisode(%q) succeeded", raw)
		}
	}
	if got, err := parseVideoShowEpisode(" 209 "); err != nil || got == nil || *got != 209 {
		t.Fatalf("parsed = %v, %v", got, err)
	}
	if got, err := parseVideoShowEpisode(" "); err != nil || got != nil {
		t.Fatalf("empty parsed = %v, %v", got, err)
	}
}

func TestPrepareShowPicksOmitsPeopleAndChannels(t *testing.T) {
	const kino = "77dd420f-36ba-4a80-84d6-3cda5047ffae"
	const flesh = "55e3fcaa-edf1-420d-8e26-65bcef8148a4"
	got := dedupeShowPicks(prepareShowPicks([]showPick{
		{ID: "462c5cd0-e8bf-42b4-9af8-a870885d51ae", Name: "Kino Casino", Archived: true},
		{ID: kino, Name: "Kino Casino", ChannelCount: 9, Show: true},
		{ID: "c13e315f-19bc-480e-8a93-e41a540c64d9", Name: "FLESH SIMULATOR", Archived: true},
		{ID: flesh, Name: "FLESH SIMULATOR", ChannelCount: 2},
		{ID: "2dbdb2c1-ca02-4f9b-80fe-c0e5b6ec2ea8", Name: "Ben Avery", Archived: true, Person: true},
		{ID: "74a8502f-a33f-4d24-8454-c7e2fa958eae", Name: "Ben Avery", ChannelCount: 3, Person: true},
		{ID: "home-page", Name: "PPP", ChannelCount: 4, Person: true},
		{ID: "one-channel", Name: "QuarteringVlogs", ChannelCount: 1},
		{ID: "empty-shell", Name: "Louis Rossmann"},
		{ID: "kind-channel", Name: "Standalone", Channel: true, ChannelCount: 3},
		{ID: "one-show", Name: "Late Show", ChannelCount: 1, Show: true},
	}), "", "")

	names := map[string]int{}
	var kinoID, fleshID string
	for _, pick := range got {
		if pick.Person || pick.Channel {
			t.Fatalf("person or channel row in picker: %#v", pick)
		}
		names[pick.Name]++
		switch pick.Name {
		case "Kino Casino":
			kinoID = pick.ID
		case "FLESH SIMULATOR":
			fleshID = pick.ID
		}
	}
	if names["Kino Casino"] != 1 || kinoID != kino {
		t.Fatalf("Kino Casino = %q x%d, want %s once", kinoID, names["Kino Casino"], kino)
	}
	if names["FLESH SIMULATOR"] != 1 || fleshID != flesh {
		t.Fatalf("FLESH SIMULATOR = %q x%d, want %s once", fleshID, names["FLESH SIMULATOR"], flesh)
	}
	if names["Late Show"] != 1 {
		t.Fatalf("a one-channel show was dropped: %#v", got)
	}
	for _, banned := range []string{"Ben Avery", "PPP", "QuarteringVlogs", "Louis Rossmann", "Standalone"} {
		if names[banned] != 0 {
			t.Fatalf("person or channel row %q was listed", banned)
		}
	}
}

func TestSuggestKinoTenTenFromPublishingShow(t *testing.T) {
	const kino = "77dd420f-36ba-4a80-84d6-3cda5047ffae"
	upload := showattr.Upload{
		Title:               "QUARTERING CRASHES OUT LOSES 3K PLAYING POKER! BLADE IN HOSPITAL! DSP DIAPER FULL!",
		PublishingCreatorID: kino,
	}
	shows := []showattr.Show{
		{CreatorID: kino, Name: "Kino Casino"},
		{CreatorID: "55e3fcaa-edf1-420d-8e26-65bcef8148a4", Name: "FLESH SIMULATOR"},
	}
	got, ok := suggestVideoShow(upload, nil, shows)
	want := showattr.Suggestion{ShowCreatorID: kino, ShowName: "Kino Casino", Reason: "publisher"}
	if !ok || got != want {
		t.Fatalf("suggestVideoShow() = %+v, %v; want %+v, true", got, ok, want)
	}
}

func TestSuggestTitleStillWinsOverPublisher(t *testing.T) {
	const kino = "77dd420f-36ba-4a80-84d6-3cda5047ffae"
	const flesh = "55e3fcaa-edf1-420d-8e26-65bcef8148a4"
	upload := showattr.Upload{Title: "FLESH SIMULATOR live", PublishingCreatorID: kino}
	shows := []showattr.Show{
		{CreatorID: kino, Name: "Kino Casino"},
		{CreatorID: flesh, Name: "FLESH SIMULATOR"},
	}
	got, ok := suggestVideoShow(upload, nil, shows)
	want := showattr.Suggestion{ShowCreatorID: flesh, ShowName: "FLESH SIMULATOR", Reason: "title"}
	if !ok || got != want {
		t.Fatalf("suggestVideoShow() = %+v, %v; want %+v, true", got, ok, want)
	}
}

func TestSuggestPublisherThatIsNotAShow(t *testing.T) {
	upload := showattr.Upload{Title: "unrelated night", PublishingCreatorID: "person-home"}
	shows := []showattr.Show{{CreatorID: "77dd420f-36ba-4a80-84d6-3cda5047ffae", Name: "Kino Casino"}}
	if _, ok := suggestVideoShow(upload, nil, shows); ok {
		t.Fatal("expected no suggestion when the publisher is not a show")
	}
}
