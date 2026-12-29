package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/people"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestSpeakerNameSafeLabel(t *testing.T) {
	const andy = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	names := map[string]people.PersonNames{
		andy: {
			Name: "Andy Warski",
			Aliases: []people.Alias{
				{Name: "Techski"},
				{Name: "Troonski", Offensive: true},
			},
		},
	}
	troon := speakeridentity.Identity{Speaker: "speaker_0", DisplayName: "Troonski", PersonID: andy}
	folded := speakeridentity.Identity{Speaker: "speaker_0", DisplayName: "  troonski ", PersonID: strings.ToUpper(andy)}
	tech := speakeridentity.Identity{Speaker: "speaker_1", DisplayName: "Techski", PersonID: andy}
	loose := speakeridentity.Identity{Speaker: "speaker_2", DisplayName: "Troonski"}
	if got := effectiveSpeakerName(troon, names); got != "Andy Warski" {
		t.Fatalf("troonski %q", got)
	}
	if got := effectiveSpeakerName(folded, names); got != "Andy Warski" {
		t.Fatalf("folded %q", got)
	}
	if got := effectiveSpeakerName(tech, names); got != "Techski" {
		t.Fatalf("techski %q", got)
	}
	if got := effectiveSpeakerName(loose, names); got != "Troonski" {
		t.Fatalf("unlinked %q", got)
	}

	identities := map[string]speakeridentity.Identity{
		"speaker_0": troon,
		"speaker_1": tech,
		"speaker_2": loose,
	}
	tags := speakerTagViews(identities, names)
	gotTags := map[string]string{}
	for _, tag := range tags {
		gotTags[tag.SpeakerID] = tag.Person
	}
	if gotTags["speaker_0"] != "Andy Warski" || gotTags["speaker_1"] != "Techski" || gotTags["speaker_2"] != "Troonski" {
		t.Fatalf("tags %#v", gotTags)
	}

	cues := attachCueSpeakers([]captions.Cue{
		{Start: 0, End: 2, Text: "one"},
		{Start: 2, End: 4, Text: "two"},
	}, []analysistimeline.Turn{
		{Start: 0, End: 2, Speaker: "speaker_0"},
		{Start: 2, End: 4, Speaker: "speaker_1"},
	}, identities, false, names)
	if len(cues) != 2 || cues[0].Person != "Andy Warski" || cues[1].Person != "Techski" {
		t.Fatalf("cues %#v", cues)
	}
}

func TestSpeakerNameDistinctPersonIDs(t *testing.T) {
	const andy = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	ids := speakerPersonIDs(map[string]speakeridentity.Identity{
		"speaker_0": {PersonID: andy, DisplayName: "Troonski"},
		"speaker_1": {PersonID: strings.ToUpper(andy), DisplayName: "Techski"},
		"speaker_2": {DisplayName: "Troonski"},
		"speaker_3": {PersonID: "  "},
	})
	if len(ids) != 1 || !strings.EqualFold(ids[0], andy) {
		t.Fatalf("ids %#v", ids)
	}
}

func TestTagPersonAliasMatch(t *testing.T) {
	dbc := &db.DatabaseConnection{Pool: new(pgxpool.Pool)}
	const andyID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const otherID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	state := speakeridentity.State{
		SourceFingerprint: "fp",
		TurnHash:          "hash",
		Turns:             []analysistimeline.Turn{{Start: 0, End: 2, Speaker: "speaker_0"}},
	}
	load := func(context.Context, *db.Queries, pgtype.UUID) (speakeridentity.State, error) {
		return state, nil
	}
	saves := 0
	var saved speakeridentity.SaveInput
	save := func(_ context.Context, in speakeridentity.SaveInput) (speakeridentity.State, error) {
		saves++
		saved = in
		return speakeridentity.State{Identities: map[string]speakeridentity.Identity{
			"speaker_0": {Speaker: "speaker_0", DisplayName: in.DisplayName},
		}}, nil
	}
	match := func(_ context.Context, name string) ([]tagPersonHit, error) {
		switch strings.ToLower(people.NormalizeName(name)) {
		case "troonski", "techski":
			return []tagPersonHit{{ID: andyID, Name: "Andy Warski"}}, nil
		case "sam":
			return []tagPersonHit{
				{ID: andyID, Name: "Andy Warski"},
				{ID: otherID, Name: "Other Sam"},
			}, nil
		default:
			return nil, nil
		}
	}
	tag := runTagPerson(dbc, load, func(context.Context, pgtype.UUID) (string, error) {
		t.Fatal("name match looked up a person id")
		return "", nil
	}, save, match)
	actor := dryRunWriteCtx()

	res, _, err := tag(actor, nil, &tagPersonArgs{VideoID: dryRunVideoID, SpeakerID: "speaker_0", Name: "Troonski", DryRun: true})
	if err != nil || saves != 0 {
		t.Fatalf("dry_run err=%v saves=%d", err, saves)
	}
	got := assertWould(t, res, wouldTag)
	if got["person"] != "Andy Warski" || got["person_id"] != andyID {
		t.Fatalf("dry_run %#v", got)
	}

	if _, _, err = tag(actor, nil, &tagPersonArgs{VideoID: dryRunVideoID, SpeakerID: "speaker_0", Name: "Sam"}); err == nil || !strings.Contains(err.Error(), "candidates") || saves != 0 {
		t.Fatalf("ambiguous err=%v saves=%d", err, saves)
	}

	res, _, err = tag(actor, nil, &tagPersonArgs{VideoID: dryRunVideoID, SpeakerID: "speaker_0", Name: "Troonski"})
	if err != nil || saves != 1 {
		t.Fatalf("write err=%v saves=%d", err, saves)
	}
	if saved.DisplayName != "Andy Warski" || uuidString(saved.PersonID) != andyID || strings.EqualFold(saved.DisplayName, "Troonski") {
		t.Fatalf("saved %#v", saved)
	}
	if toolObject(t, res)["person"] != "Andy Warski" {
		t.Fatalf("response %#v", toolObject(t, res))
	}

	res, _, err = tag(actor, nil, &tagPersonArgs{VideoID: dryRunVideoID, SpeakerID: "speaker_0", Name: "Techski"})
	if err != nil || saves != 2 {
		t.Fatalf("techski err=%v saves=%d", err, saves)
	}
	if saved.DisplayName != "Andy Warski" || uuidString(saved.PersonID) != andyID {
		t.Fatalf("techski saved %#v", saved)
	}
	if toolObject(t, res)["person"] != "Andy Warski" {
		t.Fatalf("techski response %#v", toolObject(t, res))
	}

	before := saves
	res, _, err = tag(actor, nil, &tagPersonArgs{VideoID: dryRunVideoID, SpeakerID: "speaker_0", Name: "Guest"})
	if err != nil || saves != before+1 {
		t.Fatalf("unknown err=%v saves=%d", err, saves)
	}
	if saved.DisplayName != "Guest" || saved.PersonID.Valid || toolObject(t, res)["person"] != "Guest" || toolObject(t, res)["person_id"] != nil {
		t.Fatalf("unknown saved %#v", saved)
	}
}

func TestTagPersonMatchQuery(t *testing.T) {
	sql := strings.ToLower(movedQuery(t, "matchTagPeopleSQL"))
	for _, needle := range []string{
		"not p.hidden",
		"p.merged_into is null",
		"person_aliases",
		"lower(",
	} {
		if !strings.Contains(sql, needle) {
			t.Fatalf("missing %q", needle)
		}
	}
	if strings.Contains(sql, "insert ") || strings.Contains(sql, "offensive = false") || strings.Contains(sql, "not a.offensive") {
		t.Fatal(sql)
	}
}
