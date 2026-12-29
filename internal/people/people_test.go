package people

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/wiki"
)

func TestNormalizeNameAndSlug(t *testing.T) {
	if got := NormalizeName("  Louis   Rossmann \n\t"); got != "Louis Rossmann" {
		t.Fatalf("normalize: %q", got)
	}
	if got := NormalizeName(" \t "); got != "" {
		t.Fatalf("blank: %q", got)
	}
	samples := []string{"Jace Avery", "The Quartering", "Devan Costa", "Cody's Lab", "PPP", "Andy Warski"}
	for _, sample := range samples {
		if got, want := Slug(sample), wiki.SlugFromName(sample); got != want {
			t.Fatalf("Slug(%q)=%q wiki=%q", sample, got, want)
		}
	}
	if Slug("Devan Costa") != "devan-costa" || Slug("Cody's Lab") != "cody-s-lab" {
		t.Fatal("slug shape")
	}
}

func TestMigrateRole(t *testing.T) {
	cases := []struct {
		in, want string
		bad      bool
	}{
		{in: "regular", want: RoleGuest},
		{in: " Regular ", want: RoleGuest},
		{in: "host", want: RoleHost},
		{in: "HOST", want: RoleHost},
		{in: "co-host", want: RoleCoHost},
		{in: "guest", want: RoleGuest},
		{in: "subject", want: RoleSubject},
		{in: "regulars", bad: true},
		{in: "", bad: true},
		{in: "speaker_0", bad: true},
	}
	for _, tc := range cases {
		got, err := MigrateRole(tc.in)
		if tc.bad {
			if !errors.Is(err, ErrUnknownRole) {
				t.Fatalf("MigrateRole(%q) err=%v", tc.in, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("MigrateRole(%q)=%q %v", tc.in, got, err)
		}
	}
}

func TestDecide(t *testing.T) {
	jeremy := Person{ID: "jeremy", Name: "Jeremy Hambly", Aliases: []Alias{{Name: "The Quartering"}}, WikiSlug: "quarteringvlogs", WikiTree: WikiTree}
	louis := Person{ID: "louis", Name: "Louis Rossmann"}
	quarteringPage := WikiHit{Tree: WikiTree, Slug: "the-quartering", Title: "The Quartering"}
	louisPage := WikiHit{Tree: WikiTree, Slug: "louis-rossmann", Title: "Louis Rossmann"}

	t.Run("alias", func(t *testing.T) {
		got := Decide("The Quartering", []Person{jeremy}, []WikiHit{quarteringPage})
		if !got.Single() || got.ExactPerson == nil || got.ExactPerson.Name != "Jeremy Hambly" || got.Candidates[0].Via != ViaAlias {
			t.Fatalf("%#v", got)
		}
		if got.ExactWiki == nil || got.ExactWiki.Slug != "the-quartering" {
			t.Fatalf("wiki %#v", got.ExactWiki)
		}
	})

	t.Run("case and whitespace", func(t *testing.T) {
		got := Decide("  louis   rossmann ", []Person{louis}, []WikiHit{louisPage})
		if !got.Single() || got.ExactPerson == nil || got.ExactPerson.ID != "louis" || got.Candidates[0].Via != ViaName {
			t.Fatalf("%#v", got)
		}
		if got.ExactWiki == nil || got.ExactWiki.Slug != "louis-rossmann" {
			t.Fatalf("wiki %#v", got.ExactWiki)
		}
	})

	t.Run("slug form of name", func(t *testing.T) {
		got := Decide("louis-rossmann", []Person{louis}, nil)
		if !got.Single() || got.ExactPerson == nil || got.Candidates[0].Via != ViaName {
			t.Fatalf("%#v", got)
		}
	})

	t.Run("wiki only", func(t *testing.T) {
		got := Decide("Ben Avery", nil, []WikiHit{{Tree: WikiTree, Slug: "ben-avery", Title: "Ben Avery"}})
		if !got.Single() || got.ExactPerson != nil || got.ExactWiki == nil || got.ExactWiki.Slug != "ben-avery" {
			t.Fatalf("%#v", got)
		}
		if got.Candidates[0].Via != ViaTitle {
			t.Fatalf("via %s", got.Candidates[0].Via)
		}
	})

	t.Run("create", func(t *testing.T) {
		got := Decide("Brand New", []Person{louis}, nil)
		if !got.NeedsCreate() || !got.Write || got.ExactPerson != nil || got.ExactWiki != nil {
			t.Fatalf("%#v", got)
		}
	})

	t.Run("blank", func(t *testing.T) {
		got := Decide("   ", nil, nil)
		if got.Write || got.NeedsCreate() || len(got.Candidates) != 0 {
			t.Fatalf("%#v", got)
		}
	})

	t.Run("ambiguous people", func(t *testing.T) {
		got := Decide("Alex", []Person{
			{ID: "a", Name: "Alex"},
			{ID: "b", Name: "Alex"},
		}, nil)
		if got.Write || got.ExactPerson != nil || got.ExactWiki != nil || len(got.Candidates) != 2 {
			t.Fatalf("%#v", got)
		}
		ids := map[string]bool{}
		for _, c := range got.Candidates {
			if c.Person == nil {
				t.Fatalf("candidate %#v", c)
			}
			ids[c.Person.ID] = true
		}
		if !ids["a"] || !ids["b"] {
			t.Fatalf("ids %#v", ids)
		}
	})

	t.Run("ambiguous wiki owned by someone else", func(t *testing.T) {
		got := Decide("Casey", []Person{
			{ID: "1", Name: "Casey", WikiSlug: "casey-home", WikiTree: WikiTree},
		}, []WikiHit{
			{Tree: WikiTree, Slug: "casey-other", Title: "Casey", PersonID: "2"},
		})
		if got.Write || len(got.Candidates) != 2 {
			t.Fatalf("%#v", got)
		}
	})

	t.Run("skip hidden merged and archived", func(t *testing.T) {
		got := Decide("Pat", []Person{
			{ID: "h", Name: "Pat", Hidden: true},
			{ID: "m", Name: "Pat", MergedInto: "other"},
		}, []WikiHit{
			{Tree: WikiTree, Slug: "pat", Title: "Pat", Status: statusArchived},
			{Tree: "topic", Slug: "pat", Title: "Pat"},
		})
		if !got.NeedsCreate() {
			t.Fatalf("%#v", got)
		}
	})
}

func TestPlanBackfill(t *testing.T) {
	kino := KinoCasinoCreatorID
	pages := []WikiHit{
		{Tree: WikiTree, Slug: "ben-avery", Title: "Ben Avery"},
		{Tree: WikiTree, Slug: "andy-warski", Title: "Andy Warski", CreatorID: kino},
		{Tree: WikiTree, Slug: "ppp", Title: "PPP", CreatorID: kino},
		{Tree: WikiTree, Slug: "cody-s-lab", Title: "Cody's Lab", CreatorID: kino},
		{Tree: WikiTree, Slug: "cody-slab", Title: "Cody"},
	}
	want := []Action{
		{Kind: ActionLinkWiki, PersonName: "Jace Avery", WikiTree: WikiTree, WikiSlug: "jace-avery"},
		{Kind: ActionLinkWiki, PersonName: "Jeremy Hambly", WikiTree: WikiTree, WikiSlug: "quarteringvlogs"},
		{Kind: ActionAddAlias, PersonName: "Jeremy Hambly", Alias: "The Quartering"},
		{Kind: ActionAddShowRole, PersonName: "Jeremy Hambly", ShowCreatorID: kino, Role: RoleSubject},
		{Kind: ActionLinkWiki, PersonName: "Ben Avery", WikiTree: WikiTree, WikiSlug: "ben-avery"},
		{Kind: ActionLinkWiki, PersonName: "Andy Warski", WikiTree: WikiTree, WikiSlug: "andy-warski"},
		{Kind: ActionAddShowRole, PersonName: "Andy Warski", ShowCreatorID: kino, Role: RoleHost},
		{Kind: ActionLinkWiki, PersonName: "PPP", WikiTree: WikiTree, WikiSlug: "ppp"},
		{Kind: ActionAddAlias, PersonName: "PPP", Alias: "Ashton"},
		{Kind: ActionAddShowRole, PersonName: "PPP", ShowCreatorID: kino, Role: RoleHost},
		{Kind: ActionCreateStub, PersonName: "DSP", WikiTree: WikiTree, WikiSlug: "dsp"},
		{Kind: ActionLinkWiki, PersonName: "Cody", WikiTree: WikiTree, WikiSlug: "cody-slab"},
		{
			Kind: ActionAddAlias, PersonName: "Cody", Alias: "Cody's Lab",
			FromSlug: "cody-s-lab", IntoSlug: "cody-slab", WikiTree: WikiTree, WikiSlug: "cody-slab",
		},
		{
			Kind: ActionMerge, PersonName: "Cody", Alias: "Cody's Lab",
			FromSlug: "cody-s-lab", IntoSlug: "cody-slab", WikiTree: WikiTree, WikiSlug: "cody-slab",
		},
	}
	got := PlanBackfill(nil, pages)
	if !reflect.DeepEqual(got.Actions, want) {
		t.Fatalf("actions:\n got %#v\nwant %#v", got.Actions, want)
	}
	assertShowIDOnlyOnRoles(t, got)
	if !hasMerge(got, "cody-s-lab", "cody-slab") {
		t.Fatal("missing cody merge")
	}
}

func TestPlanBackfillConditionals(t *testing.T) {
	kino := KinoCasinoCreatorID
	empty := PlanBackfill(nil, nil)
	if hasPersonAction(empty, "Ben Avery") || hasPersonAction(empty, "Devan Costa") {
		t.Fatalf("linked missing pages: %#v", empty.Actions)
	}
	if !hasKind(empty, "DSP", ActionCreateStub) || hasKind(empty, "Cody", ActionMerge) {
		t.Fatalf("empty pages: %#v", empty.Actions)
	}
	if !hasKind(empty, "Cody", ActionLinkWiki) || !hasKind(empty, "Jace Avery", ActionLinkWiki) {
		t.Fatalf("missing links: %#v", empty.Actions)
	}

	withDevan := PlanBackfill(nil, []WikiHit{{Tree: WikiTree, Slug: "devan-costa", Title: "Devan Costa"}})
	if !hasKind(withDevan, "Devan Costa", ActionLinkWiki) || hasPersonAction(withDevan, "Ben Avery") {
		t.Fatalf("devan/ben: %#v", withDevan.Actions)
	}

	dspPage := PlanBackfill(nil, []WikiHit{{Slug: "dsp", Title: "DSP", CreatorID: kino}})
	if hasKind(dspPage, "DSP", ActionCreateStub) || !hasKind(dspPage, "DSP", ActionLinkWiki) {
		t.Fatalf("dsp page: %#v", dspPage.Actions)
	}
	for _, action := range dspPage.Actions {
		if action.PersonName == "DSP" && action.WikiCreatorID != "" {
			t.Fatalf("dsp creator id %#v", action)
		}
	}

	archivedLoser := PlanBackfill(nil, []WikiHit{{Slug: "cody-s-lab", Title: "Cody's Lab", Status: statusArchived}})
	if hasKind(archivedLoser, "Cody", ActionMerge) || hasAlias(archivedLoser, "Cody", "Cody's Lab") {
		t.Fatalf("archived loser still merged: %#v", archivedLoser.Actions)
	}

	done := PlanBackfill([]Person{{
		ID: "jeremy", Name: "Jeremy Hambly", Aliases: []Alias{{Name: "the quartering"}},
		WikiTree: WikiTree, WikiSlug: "quarteringvlogs",
		Shows: []ShowLink{{PersonID: "jeremy", ShowCreatorID: kino, Role: RoleSubject}},
	}, {
		ID: "andy", Name: "Andy Warski", WikiSlug: "andy-warski", WikiTree: WikiTree,
		CreatorID: kino,
	}}, []WikiHit{
		{Slug: "andy-warski", Title: "Andy Warski", CreatorID: kino, PersonID: "andy"},
		{Slug: "ppp", Title: "PPP", CreatorID: kino},
	})
	if hasPersonAction(done, "Jeremy Hambly") {
		t.Fatalf("jeremy not idempotent: %#v", done.Actions)
	}
	var andy []Action
	for _, action := range done.Actions {
		if action.PersonName == "Andy Warski" {
			andy = append(andy, action)
		}
	}
	if len(andy) != 1 || andy[0].Kind != ActionAddShowRole || andy[0].Role != RoleHost || andy[0].ShowCreatorID != kino {
		t.Fatalf("andy %#v", andy)
	}
	if andy[0].WikiCreatorID != "" || andy[0].WikiSlug != "" {
		t.Fatalf("andy identity write %#v", andy[0])
	}
	assertShowIDOnlyOnRoles(t, done)
}

func TestStoreDryRunWritesNothing(t *testing.T) {
	ctx := context.Background()
	person := "11111111-1111-1111-1111-111111111111"
	show := KinoCasinoCreatorID
	link, err := (*Store)(nil).LinkShow(ctx, person, show, "regular", true)
	if err != nil || link.Role != RoleGuest || link.ShowCreatorID != show || link.StartsOn != "" {
		t.Fatalf("link %#v %v", link, err)
	}
	if _, err := (*Store)(nil).LinkShow(ctx, person, show, "nope", true); !errors.Is(err, ErrUnknownRole) {
		t.Fatalf("unknown role %v", err)
	}
	if _, err := (*Store)(nil).LinkShow(ctx, person, show, "host", false); !errors.Is(err, ErrDatabaseUnavailable) {
		t.Fatalf("write without db %v", err)
	}
	if err := (*Store)(nil).UnlinkShow(ctx, person, show, "host", true); err != nil {
		t.Fatal(err)
	}
	if err := (*Store)(nil).UnlinkShow(ctx, person, show, "host", false); !errors.Is(err, ErrDatabaseUnavailable) {
		t.Fatalf("unlink write %v", err)
	}
	got, err := NewStore(nil).Merge(ctx, "Cody-S-Lab", "cody-slab", true)
	if err != nil {
		t.Fatal(err)
	}
	if got.FromSlug != "cody-s-lab" || got.IntoSlug != "cody-slab" || !got.Archived || got.Deleted || !got.DryRun {
		t.Fatalf("%#v", got)
	}
	if _, err := (*Store)(nil).Merge(ctx, "cody-s-lab", "cody-slab", false); !errors.Is(err, ErrDatabaseUnavailable) {
		t.Fatalf("merge write %v", err)
	}
	if _, err := (*Store)(nil).Merge(ctx, "cody-slab", "cody-slab", true); err == nil {
		t.Fatal("self merge")
	}

	body, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(body))
	for _, banned := range []string{"delete from wiki", "delete from people", "delete from videos", "set creator_id", "people.creator_id"} {
		if strings.Contains(lower, banned) {
			t.Fatalf("store contains %q", banned)
		}
	}
}

func TestMigrationPersonShows(t *testing.T) {
	body, err := os.ReadFile("../db/sql/migrations/00134_person_shows.sql")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	lower := strings.ToLower(text)
	for _, needle := range []string{
		"aliases text[] not null default '{}'",
		"wiki_slug text null",
		"wiki_tree text null default 'creator'",
		"wiki_tree is null or wiki_tree = 'creator'",
		"people_creator_id_uidx",
		"create table person_shows",
		"co-host",
		"subject",
		"'guest'",
		"starts_on date null",
		"ends_on date null",
		"primary key (person_id, show_creator_id, role)",
		"when 'host' then 'host' else 'guest'",
		"drop table creator_hosts",
		"add column person_id uuid null references people(id) on delete set null",
		"wiki_pages_person_idx",
		"bool_or(role = 'host')",
		"else 'regular'",
	} {
		if !strings.Contains(lower, needle) {
			t.Fatalf("migration missing %q", needle)
		}
	}
	if regexp.MustCompile(`(?i)drop\s+index[^;\n]*people_creator_id_uidx`).MatchString(text) {
		t.Fatal("migration drops people_creator_id_uidx")
	}
	if regexp.MustCompile(`(?i)alter\s+table\s+people\s+drop\s+column[^;]*\bcreator_id\b`).MatchString(text) {
		t.Fatal("migration drops people.creator_id")
	}
	if strings.Contains(lower, "delete from videos") || strings.Contains(lower, "drop table people") {
		t.Fatal("migration removes people or videos")
	}
	up, down, ok := strings.Cut(lower, "-- +goose down")
	if !ok || !strings.Contains(up, "create table person_shows") || strings.Contains(up, "drop table person_shows") {
		t.Fatal("up/down split")
	}
	if strings.Contains(up, "drop index") {
		t.Fatal("up drops an index")
	}
	_ = down
}

func assertShowIDOnlyOnRoles(t *testing.T, plan BackfillPlan) {
	t.Helper()
	for _, action := range plan.Actions {
		if action.WikiCreatorID != "" || action.DeletePage {
			t.Fatalf("identity or delete write %#v", action)
		}
		if action.Kind != ActionAddShowRole && (action.ShowCreatorID != "" || action.Role != "") {
			t.Fatalf("show membership on %#v", action)
		}
		if action.WikiSlug == "andy-warski" || action.WikiSlug == "ppp" {
			if action.ShowCreatorID != "" || action.WikiCreatorID != "" {
				t.Fatalf("show id used as wiki identity %#v", action)
			}
		}
	}
}

func hasMerge(plan BackfillPlan, from, into string) bool {
	for _, action := range plan.Actions {
		if action.Kind == ActionMerge && action.FromSlug == from && action.IntoSlug == into && !action.DeletePage {
			return true
		}
	}
	return false
}

func hasPersonAction(plan BackfillPlan, name string) bool {
	for _, action := range plan.Actions {
		if action.PersonName == name {
			return true
		}
	}
	return false
}

func hasKind(plan BackfillPlan, name, kind string) bool {
	for _, action := range plan.Actions {
		if action.PersonName == name && action.Kind == kind {
			return true
		}
	}
	return false
}

func TestPlanCreate(t *testing.T) {
	ctx := context.Background()
	louisPage := []WikiHit{{Tree: WikiTree, Slug: "louis-rossmann", Title: "Louis Rossmann"}}
	linked, err := PlanCreate(context.Background(), "Louis Rossmann", nil, nil, louisPage)
	if err != nil || !linked.Write || !linked.LinkWiki || linked.CreateStub || linked.Slug != "louis-rossmann" || linked.Status != "linked" {
		t.Fatalf("link %#v %v", linked, err)
	}
	preview, err := NewStore(nil).ApplyCreate(ctx, linked, true)
	if err != nil || preview.WikiSlug != "louis-rossmann" || preview.ID != "" {
		t.Fatalf("dry link %#v %v", preview, err)
	}

	dup, err := PlanCreate(context.Background(), "louis rossmann", nil, []Person{{ID: "louis", Name: "Louis Rossmann"}}, louisPage)
	if err != nil || dup.Write || dup.Status != "duplicate" || dup.Person == nil || dup.Person.ID != "louis" {
		t.Fatalf("duplicate %#v %v", dup, err)
	}
	if _, err := NewStore(nil).ApplyCreate(ctx, dup, false); err != nil {
		t.Fatalf("duplicate write %v", err)
	}

	amb, err := PlanCreate(context.Background(), "Alex", nil, []Person{{ID: "a", Name: "Alex"}, {ID: "b", Name: "Alex"}}, nil)
	if err != nil || amb.Write || amb.Status != "ambiguous" || len(amb.Candidates) != 2 {
		t.Fatalf("ambiguous %#v %v", amb, err)
	}
	if _, err := NewStore(nil).ApplyCreate(ctx, amb, false); err != nil {
		t.Fatal(err)
	}

	stub, err := PlanCreate(context.Background(), "Test Person QA", nil, nil, nil)
	if err != nil || !stub.Write || !stub.CreateStub || stub.LinkWiki || stub.Slug != "test-person-qa" || stub.Status != "created" {
		t.Fatalf("stub %#v %v", stub, err)
	}
	preview, err = NewStore(nil).ApplyCreate(ctx, stub, true)
	if err != nil || preview.WikiSlug != "test-person-qa" || preview.Name != "Test Person QA" {
		t.Fatalf("dry stub %#v %v", preview, err)
	}
	if _, err := PlanCreate(context.Background(), "   ", nil, nil, nil); !errors.Is(err, ErrEmptyName) {
		t.Fatalf("blank %v", err)
	}
}

func TestApplyBackfillDryRun(t *testing.T) {
	ctx := context.Background()
	plan := PlanBackfill(nil, nil)
	plan.Actions = append(plan.Actions, Action{Kind: ActionMerge, FromSlug: "cody-s-lab", IntoSlug: "cody-slab", DeletePage: true})
	got, err := NewStore(nil).ApplyBackfill(ctx, plan, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Actions) != len(plan.Actions) {
		t.Fatalf("len %d", len(got.Actions))
	}
	for _, action := range got.Actions {
		if action.DeletePage {
			t.Fatalf("delete %#v", action)
		}
	}
	if _, err := NewStore(nil).ApplyBackfill(ctx, plan, false); !errors.Is(err, ErrDatabaseUnavailable) {
		t.Fatalf("write %v", err)
	}
	for _, name := range []string{"apply.go", "query.go"} {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		lower := strings.ToLower(string(body))
		for _, banned := range []string{"delete from videos", "delete from people", "delete from wiki", "set creator_id"} {
			if strings.Contains(lower, banned) {
				t.Fatalf("%s contains %q", name, banned)
			}
		}
	}
}

func TestSegmentsPartialAndHomeCreator(t *testing.T) {
	partial := SegmentsForSpeaker("vid", "speaker_0", []byte(`[{"speaker":"speaker_0"}]`))
	if len(partial) != 1 || !partial[0].Partial || partial[0].SpeakerID != "speaker_0" || partial[0].VideoID != "vid" {
		t.Fatalf("partial %#v", partial)
	}
	ranged := SegmentsForSpeaker("vid", "speaker_0", []byte(`[{"speaker":"speaker_0","start":1.5,"end":4}]`))
	if len(ranged) != 1 || ranged[0].Partial || ranged[0].Start == nil || *ranged[0].Start != 1.5 || ranged[0].End == nil || *ranged[0].End != 4 {
		t.Fatalf("range %#v", ranged)
	}
	missing := SegmentsForSpeaker("vid", "speaker_0", []byte(`[{"speaker":"speaker_1","start":1,"end":2}]`))
	if len(missing) != 1 || !missing[0].Partial {
		t.Fatalf("missing turn %#v", missing)
	}
	if err := validateHomeCreator(false, false); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatal(err)
	}
	if err := validateHomeCreator(true, true); err == nil || !strings.Contains(err.Error(), "show") {
		t.Fatal(err)
	}
	if err := validateHomeCreator(true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ErrUnknownPerson.Error(), "not found") || !strings.Contains(ErrWikiNotFound.Error(), "not found") || !strings.Contains(ErrShowNotFound.Error(), "not found") {
		t.Fatal("not found wording")
	}
}

func TestOffensiveAliasesStillMatch(t *testing.T) {
	andy := andyWarski()
	ppp := Person{ID: "ppp", Name: "PPP", Aliases: []Alias{{Name: "Ashton"}}}
	roster := []Person{andy, ppp}

	got := Decide("Troonski", roster, nil)
	if !got.Single() || got.ExactPerson == nil || got.ExactPerson.Name != "Andy Warski" || got.Candidates[0].Via != ViaAlias {
		t.Fatalf("troonski %#v", got)
	}
	got = Decide("Ashton", roster, nil)
	if !got.Single() || got.ExactPerson == nil || got.ExactPerson.Name != "PPP" || got.Candidates[0].Via != ViaAlias {
		t.Fatalf("ashton %#v", got)
	}
}

func TestSafeLabel(t *testing.T) {
	aliases := andyWarski().Aliases
	if got := SafeLabel("Andy Warski", aliases, "Troonski"); got != "Andy Warski" {
		t.Fatalf("offensive %q", got)
	}
	if got := SafeLabel("Andy Warski", aliases, "Techski"); got != "Techski" {
		t.Fatalf("public %q", got)
	}
	if got := SafeLabel("Andy Warski", aliases, "  troonski "); got != "Andy Warski" {
		t.Fatalf("fold %q", got)
	}
	if got := SafeLabel("Andy Warski", aliases, "   "); got != "Andy Warski" {
		t.Fatalf("empty %q", got)
	}
	if got := SafeLabel("Andy Warski", aliases, "  Techski  "); got != "Techski" {
		t.Fatalf("trim %q", got)
	}
}

func TestAliasFlagMutations(t *testing.T) {
	have := []Alias{{Name: "Troonski", Offensive: true}, {Name: "Techski"}}
	kept := appendAlias(have, "troonski")
	if len(kept) != 2 || !kept[0].Offensive || kept[0].Name != "Troonski" {
		t.Fatalf("append cleared flag %#v", kept)
	}
	added := appendAlias(kept, "Andy")
	if len(added) != 3 || added[2].Name != "Andy" || added[2].Offensive {
		t.Fatalf("append %#v", added)
	}
	flagged := setAlias(have, "TECHSKI", true)
	if len(flagged) != 2 || flagged[1].Name != "Techski" || !flagged[1].Offensive {
		t.Fatalf("set %#v", flagged)
	}
	if have[1].Offensive {
		t.Fatal("setAlias mutated the input")
	}
	again := setAlias(flagged, "techski", false)
	if len(again) != 2 || again[1].Offensive {
		t.Fatalf("second row %#v", again)
	}
	if _, err := dropAlias(have, "Nope"); !errors.Is(err, ErrAliasNotFound) {
		t.Fatal(err)
	}
	dropped, err := dropAlias(have, "troonski")
	if err != nil || len(dropped) != 1 || dropped[0].Name != "Techski" {
		t.Fatalf("%#v %v", dropped, err)
	}
}

func TestMigrationPersonAliasFlags(t *testing.T) {
	body, err := os.ReadFile("../db/sql/migrations/00136_person_alias_flags.sql")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	lower := strings.ToLower(text)
	up, down, ok := strings.Cut(lower, "-- +goose down")
	if !ok {
		t.Fatal("down migration")
	}
	for _, needle := range []string{
		"create table person_aliases",
		"person_id uuid not null references people(id) on delete cascade",
		"alias text not null",
		"offensive boolean not null default false",
		"primary key (person_id, alias)",
		"create unique index person_aliases_person_lower_alias_uidx",
		"on person_aliases (person_id, lower(alias))",
		"insert into person_aliases",
		"unnest(p.aliases)",
		"select id, alias, false",
	} {
		if !strings.Contains(up, needle) {
			t.Fatalf("up missing %q", needle)
		}
	}
	if strings.Contains(up, "drop table") || strings.Contains(up, "drop column") || strings.Contains(up, "delete from") {
		t.Fatal("up drops or deletes")
	}
	down = strings.TrimSpace(down)
	if down != "drop table person_aliases;" {
		t.Fatalf("down %q", down)
	}
}

func TestAliasSourceOfTruth(t *testing.T) {
	goBody, err := os.ReadFile("alias.go")
	if err != nil {
		t.Fatal(err)
	}
	sqlBody, err := os.ReadFile(filepath.Join("..", "db", "sql", "queries", "hand_internal_people_alias.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sqlText := strings.ToLower(string(sqlBody))
	for _, needle := range []string{
		"insert into person_aliases",
		"delete from person_aliases",
		"update people",
		"set aliases",
		"from person_aliases a",
	} {
		if !strings.Contains(sqlText, needle) {
			t.Fatalf("hand_internal_people_alias.sql missing %q", needle)
		}
	}
	for _, call := range []string{"AliasReplaceAliases", "AliasReplaceAliases2", "AliasReplaceAliases3", "AliasLoadAliases"} {
		if !strings.Contains(string(goBody), call) {
			t.Fatalf("alias.go missing sqlc call %q", call)
		}
	}
	combined := strings.ToLower(string(goBody)) + "\n" + sqlText
	if strings.Contains(combined, "delete from people") || strings.Contains(combined, "delete from videos") || strings.Contains(combined, "delete from wiki") {
		t.Fatal("alias queries delete people, videos, or wiki")
	}
	for _, name := range []string{"query.go", "store.go"} {
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(source), "replaceAliases") {
			t.Fatalf("%s does not sync person_aliases", name)
		}
	}
}

func andyWarski() Person {
	return Person{
		ID:   "andy",
		Name: "Andy Warski",
		Aliases: []Alias{
			{Name: "Andy"},
			{Name: "Warski"},
			{Name: "Andy Warski"},
			{Name: "Techski"},
			{Name: "Troonski", Offensive: true},
		},
	}
}

func hasAlias(plan BackfillPlan, name, alias string) bool {
	for _, action := range plan.Actions {
		if action.PersonName == name && action.Kind == ActionAddAlias && action.Alias == alias {
			return true
		}
	}
	return false
}

func TestCreatePersonWithoutAutomaticWikiPages(t *testing.T) {
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{runtimecfg.WikiAutomaticPages: false})
	plan, err := PlanCreate(ctx, "New guest", nil, nil, nil)
	if err != nil || !plan.Write || plan.CreateStub || plan.Slug != "" {
		t.Fatalf("expected a person without a wiki page, got %+v, %v", plan, err)
	}
}
