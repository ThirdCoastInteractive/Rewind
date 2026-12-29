package video_api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

func TestSpeakerIdentityPersonColorFormat(t *testing.T) {
	for _, raw := range []string{"#aabbcc", " #AABBCC ", "#000000", "#FFff00"} {
		got, err := canonicalPersonColor(raw)
		if err != nil || got != strings.ToLower(strings.TrimSpace(raw)) {
			t.Fatalf("canonicalPersonColor(%q) = %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"red", "#abc", "#gggggg", "#aabbccd", "aabbcc", "#aa-bcc"} {
		if _, err := canonicalPersonColor(raw); !errors.Is(err, errPersonColorFormat) {
			t.Fatalf("canonicalPersonColor(%q) err = %v", raw, err)
		}
	}
	if got, err := canonicalPersonColor("  "); err != nil || got != "" {
		t.Fatalf("empty color = %q, %v", got, err)
	}

	status, message := speakerPersonColorStatus(errPersonColorFormat)
	if status != http.StatusBadRequest || message != "Enter a color like #rrggbb." {
		t.Fatalf("format status = %d %q", status, message)
	}
	status, message = speakerPersonColorStatus(errPersonColorTaken)
	if status != http.StatusConflict || message != "That color is already used by someone else." {
		t.Fatalf("taken status = %d %q", status, message)
	}
	status, message = speakerPersonColorStatus(speakeridentity.ErrInvalidReference)
	if status != http.StatusBadRequest || message != "Choose an existing person." {
		t.Fatalf("missing person status = %d %q", status, message)
	}
	status, message = speakerPersonColorStatus(errors.New("database unavailable"))
	if status != http.StatusInternalServerError || message != "Could not save the speaker identity." {
		t.Fatalf("color failure status = %d %q", status, message)
	}
}

func TestSpeakerIdentityPersonColorSkippedWithoutDatabase(t *testing.T) {
	if color, err := saveSpeakerPersonColor(context.Background(), nil, pgtype.UUID{}, ""); err != nil || color != "" {
		t.Fatalf("empty color = %q, %v", color, err)
	}
	if color, err := saveSpeakerPersonColor(context.Background(), nil, pgtype.UUID{}, "#aabbcc"); err != nil || color != "" {
		t.Fatalf("color without a person = %q, %v", color, err)
	}
	if _, err := saveSpeakerPersonColor(context.Background(), nil, pgtype.UUID{}, "blue"); !errors.Is(err, errPersonColorFormat) {
		t.Fatalf("bad color without a database err = %v", err)
	}
	var person pgtype.UUID
	if err := person.Scan("11111111-1111-1111-1111-111111111111"); err != nil {
		t.Fatal(err)
	}
	if _, err := saveSpeakerPersonColor(context.Background(), nil, person, "#aabbcc"); err == nil {
		t.Fatal("color update with no database returned success")
	}
}

func TestSpeakerIdentitySaveInputReadsPersonColor(t *testing.T) {
	input := speakerIdentitySaveInput{PersonColor: "#aabbcc", PersonColorSignal: "#112233"}
	normalizeSpeakerIdentityInput(&input)
	if input.PersonColor != "#aabbcc" {
		t.Fatalf("payload color = %q", input.PersonColor)
	}
	input = speakerIdentitySaveInput{PersonColorSignal: "#112233"}
	normalizeSpeakerIdentityInput(&input)
	if input.PersonColor != "#112233" {
		t.Fatalf("signal color = %q", input.PersonColor)
	}
	request := httptest.NewRequest("POST", "/", strings.NewReader(`{"person_color":"#00ff00","identityPersonColor":"#ff00ff"}`))
	var decoded speakerIdentitySaveInput
	if err := datastar.ReadSignals(request, &decoded); err != nil {
		t.Fatal(err)
	}
	normalizeSpeakerIdentityInput(&decoded)
	if decoded.PersonColor != "#00ff00" {
		t.Fatalf("decoded color = %#v", decoded)
	}
}

func TestSpeakerIdentityBadgeSetsPersonColor(t *testing.T) {
	const personID = "11111111-1111-1111-1111-111111111111"
	state := speakeridentity.State{Identities: map[string]speakeridentity.Identity{
		"speaker_0": {Speaker: "speaker_0", DisplayName: "Host", PersonID: personID},
	}}
	badge := speakerBadge(state, " speaker_0 ", map[string]string{personID: "#aabbcc"})
	if badge.PersonID != personID || badge.Color != "#aabbcc" || badge.DisplayName != "Host" {
		t.Fatalf("badge = %#v", badge)
	}
	if plain := speakerBadge(state, "speaker_0", nil); plain.Color != "" || plain.PersonID != personID {
		t.Fatalf("badge without colors = %#v", plain)
	}
}

func TestSpeakerIdentityPeopleQueryIncludesWikiAndColor(t *testing.T) {
	people := mustNamedQuery(t, "SpeakerIdentityPeople")
	person := mustNamedQuery(t, "SpeakerIdentityPersonByID")
	colors := mustNamedQuery(t, "SpeakerPersonColors")
	for _, query := range []string{people, person} {
		for _, want := range []string{
			"NULLIF(p.wiki_tree, '')",
			"NULLIF(p.wiki_slug, '')",
			"person_id = p.id",
			"ORDER BY tree, slug LIMIT 1",
			"COALESCE(p.color, '')",
		} {
			if !strings.Contains(query, want) {
				t.Fatalf("query missing %s:\n%s", want, query)
			}
		}
	}
	if !strings.Contains(people, "LIMIT 200") || !strings.Contains(people, "hidden = false") {
		t.Fatalf("people list query = %s", people)
	}
	if !strings.Contains(person, "WHERE p.id = $1") {
		t.Fatalf("person query = %s", person)
	}
	if !strings.Contains(colors, "COALESCE(color, '')") || !strings.Contains(colors, "ANY($1::uuid[])") {
		t.Fatalf("color query = %s", colors)
	}
	if !strings.Contains(speakerPersonWikiQuery, "NULLIF(p.wiki_tree, '')") || !strings.Contains(speakerPersonWikiQuery, "NULLIF(p.wiki_slug, '')") || strings.Contains(speakerPersonWikiQuery, "p.color") {
		t.Fatalf("wiki pair query = %s", speakerPersonWikiQuery)
	}
	ids := collectPersonUUIDs([]string{"", "not-a-uuid", "11111111-1111-1111-1111-111111111111", "11111111-1111-1111-1111-111111111111"})
	if len(ids) != 1 || !ids[0].Valid {
		t.Fatalf("person ids = %#v", ids)
	}
}

func TestAudioAnalysisTurnCueText(t *testing.T) {
	cues := []components.TranscriptCue{
		{Start: 0, End: 1, Text: "before"},
		{Start: 1, End: 2, Text: " touch start "},
		{Start: 1.5, End: 2.5, Text: "  inside  "},
		{Start: 2.5, End: 3.5, Text: "overlap"},
		{Start: 3, End: 4, Text: "after"},
		{Start: 1.2, End: 1.4, Text: "   "},
	}
	got := speakerTurnCueText(1, 3, cues)
	if got != "touch start\ninside\noverlap" {
		t.Fatalf("turn text = %q", got)
	}
	exact := strings.Repeat("á", 800)
	if speakerTurnCueText(0, 1, []components.TranscriptCue{{Start: 0, End: 1, Text: exact}}) != exact {
		t.Fatal("800-rune text was truncated")
	}
	long := speakerTurnCueText(0, 1, []components.TranscriptCue{{Start: 0, End: 1, Text: exact + "z"}})
	if utf8.RuneCountInString(long) != 801 || !strings.HasSuffix(long, "…") || !strings.HasPrefix(long, exact) {
		t.Fatalf("capped text = %q (%d runes)", long, utf8.RuneCountInString(long))
	}
	turns := []templates.AudioSpeakerTurn{{Start: 1, End: 3, Text: ""}}
	attachPagedSpeakerTurnText(context.Background(), nil, pgtype.UUID{}, turns)
	if turns[0].Text != "" {
		t.Fatalf("nil database filled turn text %q", turns[0].Text)
	}
}

func TestAudioAnalysisPersonColorOnBothTurnSlices(t *testing.T) {
	full := []templates.AudioSpeakerTurn{{Start: 0, End: 1, Speaker: "speaker_0", Text: "keep"}}
	paged := append([]templates.AudioSpeakerTurn(nil), full...)
	identities := map[string]components.SpeakerBadge{
		"speaker_0": {Speaker: "speaker_0", DisplayName: "Host", PersonID: "p", Color: "#112233"},
	}
	assignSpeakerTurnIdentityAndColor(full, identities)
	assignSpeakerTurnIdentityAndColor(paged, identities)
	if full[0].Color != "#112233" || full[0].Identity.Color != "#112233" || full[0].Identity.DisplayName != "Host" {
		t.Fatalf("full turn = %#v", full[0])
	}
	if paged[0].Color != "#112233" || paged[0].Text != "keep" {
		t.Fatalf("paged turn = %#v", paged[0])
	}
	paged[0].Color = "#ffffff"
	if full[0].Color != "#112233" {
		t.Fatal("paged turns alias the full turn slice")
	}
}

func TestAudioAnalysisWikiAutofillFromPerson(t *testing.T) {
	view := templates.AudioAnalysisView{
		IdentityPersonID:      "p1",
		IdentityWikiSelection: "|",
		PersonOptions: []templates.AudioPersonOption{
			{ID: "p1", Name: "Host", WikiTree: "creator", WikiSlug: "host", Color: "#aabbcc"},
		},
	}
	fillIdentityWikiFromPerson(&view)
	if view.IdentityWikiTree != "creator" || view.IdentityWikiSlug != "host" || view.IdentityWikiSelection != "creator|host" {
		t.Fatalf("autofill = %#v", view)
	}
	view.IdentityWikiTree = "topic"
	view.IdentityWikiSlug = ""
	view.IdentityWikiSelection = "|"
	fillIdentityWikiFromPerson(&view)
	if view.IdentityWikiTree != "topic" || view.IdentityWikiSlug != "" {
		t.Fatalf("partial identity wiki was replaced: %#v", view)
	}
	partial := templates.AudioAnalysisView{
		IdentityPersonID: "p1",
		PersonOptions:    []templates.AudioPersonOption{{ID: "p1", WikiTree: "creator"}},
	}
	fillIdentityWikiFromPerson(&partial)
	if partial.IdentityWikiTree != "" || partial.IdentityWikiSlug != "" || partial.IdentityWikiSelection != "" {
		t.Fatalf("partial person page filled wiki: %#v", partial)
	}
}

func TestWikiOptionSelectionUsesPersonPageWhenEmpty(t *testing.T) {
	tree, slug := resolveSpeakerWikiSelection("", "", "creator", "host")
	if tree != "creator" || slug != "host" {
		t.Fatalf("empty selection = %s/%s", tree, slug)
	}
	tree, slug = resolveSpeakerWikiSelection("  ", "  ", "people", "ada")
	if tree != "people" || slug != "ada" {
		t.Fatalf("blank selection = %s/%s", tree, slug)
	}
	tree, slug = resolveSpeakerWikiSelection("topic", "", "creator", "host")
	if tree != "topic" || slug != "" {
		t.Fatalf("partial selection = %s/%s", tree, slug)
	}
	tree, slug = resolveSpeakerWikiSelection("", "", "creator", "")
	if tree != "" || slug != "" {
		t.Fatalf("partial person page = %s/%s", tree, slug)
	}
	if gotTree, gotSlug, err := speakerPersonWikiPair(context.Background(), nil, "not-a-uuid"); err != nil || gotTree != "" || gotSlug != "" {
		t.Fatalf("non-uuid person = %s/%s %v", gotTree, gotSlug, err)
	}
	if _, _, err := speakerPersonWikiPair(context.Background(), nil, "11111111-1111-1111-1111-111111111111"); err == nil {
		t.Fatal("uuid person lookup succeeded without a database")
	}
}
