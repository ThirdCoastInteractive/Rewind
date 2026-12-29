package showattr

import "testing"

func TestSuggestMirror(t *testing.T) {
	upload := Upload{Title: "Friday stream", PublishingCreatorID: "ppp"}
	mates := []Mate{{PublishingCreatorID: "kino"}}
	shows := []Show{{
		CreatorID:              "kino",
		Name:                   "Kino",
		HostPersonalCreatorIDs: []string{"ppp"},
	}}
	got, ok := Suggest(upload, mates, shows)
	want := Suggestion{ShowCreatorID: "kino", ShowName: "Kino", Reason: "mirror"}
	if !ok || got != want {
		t.Fatalf("Suggest() = %+v, %v; want %+v, true", got, ok, want)
	}
}

func TestSuggestTitle(t *testing.T) {
	upload := Upload{Title: "Kino Casino live", PublishingCreatorID: "ppp"}
	shows := []Show{{
		CreatorID: "kino",
		Name:      "Kino Casino",
	}}
	got, ok := Suggest(upload, nil, shows)
	want := Suggestion{ShowCreatorID: "kino", ShowName: "Kino Casino", Reason: "title"}
	if !ok || got != want {
		t.Fatalf("Suggest() = %+v, %v; want %+v, true", got, ok, want)
	}
}

func TestSuggestTitleCaseInsensitive(t *testing.T) {
	upload := Upload{Title: "late night KINO CASINO LIVE", PublishingCreatorID: "ppp"}
	shows := []Show{{CreatorID: "kino", Name: "Kino Casino"}}
	got, ok := Suggest(upload, nil, shows)
	want := Suggestion{ShowCreatorID: "kino", ShowName: "Kino Casino", Reason: "title"}
	if !ok || got != want {
		t.Fatalf("Suggest() = %+v, %v; want %+v, true", got, ok, want)
	}
}

func TestSuggestPublisherIsShow(t *testing.T) {
	upload := Upload{Title: "Kino Casino live", PublishingCreatorID: "kino"}
	mates := []Mate{{PublishingCreatorID: "kino"}}
	shows := []Show{{
		CreatorID:              "kino",
		Name:                   "Kino Casino",
		HostPersonalCreatorIDs: []string{"kino", "ppp"},
	}}
	if _, ok := Suggest(upload, mates, shows); ok {
		t.Fatal("expected no suggestion when the publisher is the show")
	}
}

func TestSuggestHostMembershipAlone(t *testing.T) {
	upload := Upload{Title: "unrelated late night", PublishingCreatorID: "ppp"}
	mates := []Mate{{PublishingCreatorID: "other"}}
	shows := []Show{{
		CreatorID:              "kino",
		Name:                   "Kino Casino",
		HostPersonalCreatorIDs: []string{"ppp"},
	}}
	if _, ok := Suggest(upload, mates, shows); ok {
		t.Fatal("expected no suggestion from host membership alone")
	}
}

func TestSuggestMateWithoutHost(t *testing.T) {
	upload := Upload{Title: "hello", PublishingCreatorID: "ppp"}
	mates := []Mate{{PublishingCreatorID: "kino"}}
	shows := []Show{{CreatorID: "kino", Name: "Kino"}}
	if _, ok := Suggest(upload, mates, shows); ok {
		t.Fatal("expected no mirror without host membership")
	}
}

func TestSuggestTwoShowsNamedInTitle(t *testing.T) {
	upload := Upload{Title: "Kino Casino live with Timcast", PublishingCreatorID: "ppp"}
	shows := []Show{
		{CreatorID: "kino", Name: "Kino Casino"},
		{CreatorID: "timcast", Name: "Timcast"},
	}
	if _, ok := Suggest(upload, nil, shows); ok {
		t.Fatal("expected no suggestion when two show names match")
	}
}

func TestSuggestShorterNameInsideLongerMatch(t *testing.T) {
	upload := Upload{Title: "Kino Casino live", PublishingCreatorID: "ppp"}
	shows := []Show{
		{CreatorID: "kino", Name: "Kino Casino"},
		{CreatorID: "kino-short", Name: "Kino"},
	}
	if _, ok := Suggest(upload, nil, shows); ok {
		t.Fatal("expected no suggestion when a shorter show name is also contained")
	}
}

func TestSuggestMirrorPreferredOverTitle(t *testing.T) {
	upload := Upload{Title: "Timcast live", PublishingCreatorID: "ppp"}
	mates := []Mate{{PublishingCreatorID: "kino"}}
	shows := []Show{
		{CreatorID: "kino", Name: "Kino", HostPersonalCreatorIDs: []string{"ppp"}},
		{CreatorID: "timcast", Name: "Timcast"},
	}
	got, ok := Suggest(upload, mates, shows)
	want := Suggestion{ShowCreatorID: "kino", ShowName: "Kino", Reason: "mirror"}
	if !ok || got != want {
		t.Fatalf("Suggest() = %+v, %v; want %+v, true", got, ok, want)
	}
}

func TestSuggestSameShowMirrorBeatsItsTitle(t *testing.T) {
	upload := Upload{Title: "Kino Casino live", PublishingCreatorID: "ppp"}
	mates := []Mate{{PublishingCreatorID: "kino"}}
	shows := []Show{{
		CreatorID:              "kino",
		Name:                   "Kino Casino",
		HostPersonalCreatorIDs: []string{"ppp"},
	}}
	got, ok := Suggest(upload, mates, shows)
	want := Suggestion{ShowCreatorID: "kino", ShowName: "Kino Casino", Reason: "mirror"}
	if !ok || got != want {
		t.Fatalf("Suggest() = %+v, %v; want %+v, true", got, ok, want)
	}
}

func TestSuggestTwoMirrorMatches(t *testing.T) {
	upload := Upload{Title: "hello", PublishingCreatorID: "ppp"}
	mates := []Mate{{PublishingCreatorID: "kino"}, {PublishingCreatorID: "timcast"}}
	shows := []Show{
		{CreatorID: "kino", Name: "Kino", HostPersonalCreatorIDs: []string{"ppp"}},
		{CreatorID: "timcast", Name: "Timcast", HostPersonalCreatorIDs: []string{"ppp"}},
	}
	if _, ok := Suggest(upload, mates, shows); ok {
		t.Fatal("expected no suggestion when two mirrors match")
	}
}

func TestSuggestEmptyName(t *testing.T) {
	upload := Upload{Title: "Kino Casino live", PublishingCreatorID: "ppp"}
	shows := []Show{{CreatorID: "kino", Name: ""}}
	if _, ok := Suggest(upload, nil, shows); ok {
		t.Fatal("expected no suggestion for an empty show name")
	}
}

func TestSuggestEmptyIDs(t *testing.T) {
	upload := Upload{Title: "Kino Casino live", PublishingCreatorID: ""}
	mates := []Mate{{PublishingCreatorID: ""}}
	shows := []Show{{
		CreatorID:              "",
		Name:                   "Kino Casino",
		HostPersonalCreatorIDs: []string{""},
	}}
	if _, ok := Suggest(upload, mates, shows); ok {
		t.Fatal("expected no suggestion for empty ids")
	}
}
