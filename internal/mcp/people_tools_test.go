package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/people"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

func TestPeopleToolsRegisteredAndOffLive(t *testing.T) {
	names := listedToolDescriptions(t, newServer(nil))
	write := []string{
		"create_person", "update_person", "add_alias", "remove_alias", "merge_people", "link_person",
		"link_person_show", "unlink_person_show", "link_speaker_person",
		"archive_clips", "restore_clips",
	}
	read := []string{"list_people", "get_person", "find_segments_by_person", "get_show_cast"}
	for _, name := range append(append([]string{}, write...), read...) {
		desc, ok := names[name]
		if !ok {
			t.Fatalf("missing %s", name)
		}
		lower := strings.ToLower(desc)
		if !strings.Contains(lower, "top pane") || !strings.Contains(lower, "bottom pane") || !strings.Contains(desc, "Andy Warski") || !strings.Contains(desc, "Jeremy Hambly") || !strings.Contains(desc, "PPP") {
			t.Fatalf("%s description %q", name, desc)
		}
		if _, listed := liveMCPToolAllowlist()[name]; listed {
			t.Fatalf("%s is on the Live allowlist", name)
		}
	}
	for _, name := range write {
		desc := names[name]
		if !strings.Contains(desc, "dry_run") || !strings.Contains(desc, "mcp:write") {
			t.Fatalf("%s description %q", name, desc)
		}
	}
	for _, name := range read {
		if !strings.Contains(names[name], "Read-only") {
			t.Fatalf("%s description %q", name, names[name])
		}
	}
	srv := newServer(nil)
	srv.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	live := listedToolDescriptions(t, srv)
	if _, ok := live["list_people"]; ok {
		t.Fatal("Live catalog exposed list_people")
	}
	if _, ok := live["get_transcript"]; !ok {
		t.Fatal("Live catalog hid get_transcript")
	}
}

func TestCreatePersonDecide(t *testing.T) {
	ctx := dryRunWriteCtx()
	page := []people.WikiHit{{Tree: people.WikiTree, Slug: "louis-rossmann", Title: "Louis Rossmann"}}
	linked := &memoryPeople{pages: page}
	res, _, err := createPerson(linked)(ctx, nil, &createPersonArgs{Name: "Louis Rossmann", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	got := toolObject(t, res)
	if got["status"] != "linked" || got["slug"] != "louis-rossmann" || got["wiki_url"] != "/wiki/creator/louis-rossmann" || got["create_stub"] != false || got["wrote"] != false || linked.writes != 0 || len(linked.dry) != 1 || !linked.dry[0] {
		t.Fatalf("linked %#v writes=%d dry=%v", got, linked.writes, linked.dry)
	}

	dup := &memoryPeople{roster: []people.Person{{ID: "louis", Name: "Louis Rossmann"}}, pages: page}
	res, _, err = createPerson(dup)(ctx, nil, &createPersonArgs{Name: "louis rossmann", DryRun: false})
	if err != nil {
		t.Fatal(err)
	}
	got = toolObject(t, res)
	if got["status"] != "duplicate" || got["wrote"] != false || dup.writes != 0 || len(dup.dry) != 0 {
		t.Fatalf("duplicate %#v writes=%d", got, dup.writes)
	}

	amb := &memoryPeople{roster: []people.Person{{ID: "a", Name: "Alex"}, {ID: "b", Name: "Alex"}}}
	res, _, err = createPerson(amb)(ctx, nil, &createPersonArgs{Name: "Alex"})
	if err != nil {
		t.Fatal(err)
	}
	got = toolObject(t, res)
	cands, _ := got["candidates"].([]any)
	if got["status"] != "ambiguous" || got["wrote"] != false || len(cands) != 2 || amb.writes != 0 {
		t.Fatalf("ambiguous %#v writes=%d", got, amb.writes)
	}

	stub := &memoryPeople{}
	res, _, err = createPerson(stub)(ctx, nil, &createPersonArgs{Name: "Test Person QA", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	got = toolObject(t, res)
	if got["status"] != "created" || got["slug"] != "test-person-qa" || got["create_stub"] != true || got["wrote"] != false || stub.writes != 0 || len(stub.dry) != 1 {
		t.Fatalf("stub %#v writes=%d dry=%v", got, stub.writes, stub.dry)
	}
}

func TestPeopleShowMergeAndUnknown(t *testing.T) {
	ctx := dryRunWriteCtx()
	store := people.NewStore(nil)
	person := "11111111-1111-1111-1111-111111111111"
	show := people.KinoCasinoCreatorID
	res, _, err := linkPersonShow(store)(ctx, nil, &personShowArgs{PersonID: person, ShowCreatorID: show, Role: "host", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	got := toolObject(t, res)
	if got["role"] != people.RoleHost || got["wrote"] != false || got["dry_run"] != true {
		t.Fatalf("link %#v", got)
	}
	if _, _, err = linkPersonShow(store)(ctx, nil, &personShowArgs{PersonID: person, ShowCreatorID: show, Role: "nope", DryRun: true}); !errors.Is(err, people.ErrUnknownRole) {
		t.Fatal(err)
	}
	if _, _, err = unlinkPersonShow(store)(ctx, nil, &personShowArgs{PersonID: person, ShowCreatorID: show, Role: "subject", DryRun: true}); err != nil {
		t.Fatal(err)
	}
	res, _, err = mergePeople(store)(ctx, nil, &mergePeopleArgs{FromSlug: "Cody-S-Lab", IntoSlug: "cody-slab", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	got = toolObject(t, res)
	if got["from_slug"] != "cody-s-lab" || got["into_slug"] != "cody-slab" || got["archived"] != true || got["deleted"] != false || got["delete_page"] != false || got["wrote"] != false {
		t.Fatalf("merge %#v", got)
	}
	idMerger := &memoryPeople{mergeResult: people.PersonMergeResult{FromID: person, IntoID: "22222222-2222-2222-2222-222222222222", DryRun: true, AliasCount: 2, ReferenceConflicts: 1}}
	res, _, err = mergePeople(idMerger)(ctx, nil, &mergePeopleArgs{FromID: person, IntoID: idMerger.mergeResult.IntoID, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	got = toolObject(t, res)
	if got["from_person_id"] != person || got["into_person_id"] != idMerger.mergeResult.IntoID || got["aliases"] != float64(2) || got["reference_conflicts"] != float64(1) || got["dry_run"] != true || got["wrote"] != false || idMerger.mergeCalls != 1 {
		t.Fatalf("person-ID merge %#v calls=%d", got, idMerger.mergeCalls)
	}
	if _, _, err = mergePeople(idMerger)(ctx, nil, &mergePeopleArgs{FromID: person, IntoSlug: "bad"}); err == nil {
		t.Fatal("mixed person IDs and legacy slugs accepted")
	}
	if _, _, err = getPerson(stubPeople{})(ctx, nil, &getPersonArgs{ID: person}); err == nil || !strings.Contains(err.Error(), "person not found") {
		t.Fatal(err)
	}
	if _, _, err = findSegments(stubPeople{})(ctx, nil, &segmentsArgs{PersonID: person}); err == nil || !strings.Contains(err.Error(), "person not found") {
		t.Fatal(err)
	}
	if _, _, err = getShowCast(stubPeople{})(ctx, nil, &showCastArgs{ShowCreatorID: show}); err == nil || !strings.Contains(err.Error(), "show not found") {
		t.Fatal(err)
	}
	if _, _, err = updatePerson(stubPeople{})(ctx, nil, &updatePersonArgs{ID: person, DryRun: true}); err == nil || !strings.Contains(err.Error(), "person not found") {
		t.Fatal(err)
	}
}

func TestArchiveClipsDryRunWritesNothing(t *testing.T) {
	ctx := dryRunWriteCtx()
	const id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const missing = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	writes := 0
	source := func(context.Context, archiveClipArgs) ([]clipHit, error) {
		return []clipHit{{ID: id, VideoID: "cccccccc-cccc-cccc-cccc-cccccccccccc", CreatedAt: time.Now().Add(-48 * time.Hour)}}, nil
	}
	write := func(context.Context, []string, bool) error {
		writes++
		return errors.New("wrote")
	}
	fn := runArchiveClips(nil, false, source, write)
	res, _, err := fn(ctx, nil, &archiveClipArgs{IDs: []string{id}, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	got := toolObject(t, res)
	ids, _ := got["ids"].([]any)
	if got["count"] != float64(1) || len(ids) != 1 || ids[0] != id || got["wrote"] != false || writes != 0 {
		t.Fatalf("dry %#v writes=%d", got, writes)
	}
	if _, _, err = fn(ctx, nil, &archiveClipArgs{IDs: []string{missing}, DryRun: true}); err == nil || !strings.Contains(err.Error(), "clip not found") || writes != 0 {
		t.Fatalf("unknown %v writes=%d", err, writes)
	}
	blocked := runArchiveClips(nil, false, func(context.Context, archiveClipArgs) ([]clipHit, error) {
		return []clipHit{{ID: id, InProject: true}}, nil
	}, write)
	if _, _, err = blocked(ctx, nil, &archiveClipArgs{IDs: []string{id}, DryRun: true}); err == nil || !strings.Contains(err.Error(), "stitch project") || writes != 0 {
		t.Fatalf("project %v writes=%d", err, writes)
	}
	res, _, err = blocked(ctx, nil, &archiveClipArgs{IDs: []string{id}, DryRun: true, Force: true})
	if err != nil || writes != 0 {
		t.Fatalf("force err=%v writes=%d", err, writes)
	}
	if toolObject(t, res)["count"] != float64(1) {
		t.Fatalf("force %#v", toolObject(t, res))
	}

	body, err := os.ReadFile("../db/sql/migrations/00135_clip_archive.sql")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ToLower(string(body))
	if !strings.Contains(text, "add column archived_at timestamptz null") || strings.Contains(text, "delete from") || strings.Contains(text, "drop table") {
		t.Fatalf("migration %s", text)
	}
	_, down, ok := strings.Cut(text, "-- +goose down")
	if !ok || !strings.Contains(down, "drop column if exists archived_at") {
		t.Fatal("down migration")
	}
}

func TestAliasToolsDryRunAndMissing(t *testing.T) {
	ctx := dryRunWriteCtx()
	andyID := "11111111-1111-1111-1111-111111111111"
	pppID := "22222222-2222-2222-2222-222222222222"
	andy := people.Person{
		ID:   andyID,
		Name: "Andy Warski",
		Aliases: []people.Alias{
			{Name: "Andy"},
			{Name: "Warski"},
			{Name: "Andy Warski"},
			{Name: "Techski"},
			{Name: "Troonski", Offensive: true},
		},
	}
	ppp := people.Person{ID: pppID, Name: "PPP", Aliases: []people.Alias{{Name: "Ashton"}}}
	store := &memoryPeople{roster: []people.Person{andy, ppp}}

	res, _, err := getPerson(store)(ctx, nil, &getPersonArgs{ID: andyID})
	if err != nil {
		t.Fatal(err)
	}
	assertAliasView(t, toolObject(t, res)["person"])

	res, _, err = listPeople(store)(ctx, nil, &listPeopleArgs{})
	if err != nil {
		t.Fatal(err)
	}
	listed, _ := toolObject(t, res)["people"].([]any)
	if len(listed) != 2 {
		t.Fatalf("list %#v", listed)
	}
	assertAliasView(t, listed[0])
	pppView, _ := listed[1].(map[string]any)
	if pppView["name"] != "PPP" || !stringListHas(pppView["public_aliases"], "Ashton") {
		t.Fatalf("ppp %#v", pppView)
	}

	res, _, err = addAlias(store)(ctx, nil, &addAliasArgs{PersonID: andyID, Alias: "Drew", Offensive: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	got := toolObject(t, res)
	if got["wrote"] != false || got["dry_run"] != true || store.writes != 0 || len(store.dry) != 1 || !store.dry[0] {
		t.Fatalf("dry %#v writes=%d dry=%v", got, store.writes, store.dry)
	}
	if len(store.roster[0].Aliases) != 5 || aliasNamed(store.roster[0].Aliases, "Drew") {
		t.Fatalf("dry run wrote %#v", store.roster[0].Aliases)
	}
	if _, _, err = removeAlias(store)(ctx, nil, &removeAliasArgs{PersonID: andyID, Alias: "Nope", DryRun: false}); err == nil || !strings.Contains(err.Error(), "alias not found") || store.writes != 0 {
		t.Fatalf("missing alias %v writes=%d", err, store.writes)
	}
	if _, _, err = addAlias(store)(ctx, nil, &addAliasArgs{PersonID: "33333333-3333-3333-3333-333333333333", Alias: "Drew", DryRun: true}); err == nil || !strings.Contains(err.Error(), "person not found") || store.writes != 0 {
		t.Fatalf("missing person %v writes=%d", err, store.writes)
	}
}

func TestListPeopleSearchAliasesAndConflicts(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		args    listPeopleArgs
		search  string
		wantErr string
	}{
		{name: "legacy name", args: listPeopleArgs{Name: "Andy"}, search: "Andy"},
		{name: "q", args: listPeopleArgs{Q: " Andy "}, search: "Andy"},
		{name: "filter alias", args: listPeopleArgs{Filter: "Andy"}, search: "Andy"},
		{name: "matching aliases", args: listPeopleArgs{Name: "Andy", Q: "andy", Filter: " ANDY "}, search: "Andy"},
		{name: "conflicting q and filter", args: listPeopleArgs{Q: "Andy", Filter: "PPP"}, wantErr: "name, q, and filter must match when more than one is provided"},
		{name: "conflict with legacy name", args: listPeopleArgs{Name: "Andy", Q: "PPP"}, wantErr: "name, q, and filter must match when more than one is provided"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &memoryPeople{}
			args := tc.args
			args.ShowCreatorID, args.Role = "show-id", people.RoleHost
			_, _, err := listPeople(store)(ctx, nil, &args)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("error=%v want %q", err, tc.wantErr)
				}
				if store.listCalls != 0 {
					t.Fatalf("conflict reached store %d times", store.listCalls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if store.listCalls != 1 || store.lastFilter.Name != tc.search || store.lastFilter.ShowCreatorID != "show-id" || store.lastFilter.Role != people.RoleHost {
				t.Fatalf("filter=%#v calls=%d", store.lastFilter, store.listCalls)
			}
		})
	}
}

func TestListPeopleSchemaKeepsSearchAliasesAndFilters(t *testing.T) {
	ctx := context.Background()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fixture", Version: "1"}, nil)
	registerPeopleToolHandlers(srv, &memoryPeople{}, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "fixture", Version: "1"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(findTool(t, listed.Tools, "list_people").InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	properties, _ := schema["properties"].(map[string]any)
	for _, name := range []string{"name", "q", "filter", "show_creator_id", "role"} {
		if _, ok := properties[name]; !ok {
			t.Errorf("list_people schema missing %q: %s", name, data)
		}
	}
}

func assertAliasView(t *testing.T, raw any) {
	t.Helper()
	person, _ := raw.(map[string]any)
	if person["name"] != "Andy Warski" {
		t.Fatalf("name %#v", person["name"])
	}
	aliases, _ := person["aliases"].([]any)
	var troonski bool
	for _, item := range aliases {
		row, _ := item.(map[string]any)
		if row["name"] == "Troonski" {
			troonski = row["offensive"] == true
		}
	}
	if !troonski {
		t.Fatalf("aliases %#v", aliases)
	}
	if stringListHas(person["public_aliases"], "Troonski") || !stringListHas(person["public_aliases"], "Techski") {
		t.Fatalf("public %#v", person["public_aliases"])
	}
}

func stringListHas(raw any, want string) bool {
	list, _ := raw.([]any)
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func aliasNamed(aliases []people.Alias, name string) bool {
	for _, alias := range aliases {
		if alias.Name == name {
			return true
		}
	}
	return false
}

func TestLinkSpeakerDryRunDoesNotSave(t *testing.T) {
	ctx := dryRunWriteCtx()
	const video = "11111111-1111-1111-1111-111111111111"
	saves := 0
	store := &memoryPeople{roster: []people.Person{
		{ID: "ppp", Name: "PPP", Aliases: []people.Alias{{Name: "Ashton"}}},
		{ID: "other", Name: "PPP"},
	}}
	fn := runLinkSpeakerPerson(store, nil, nil, func(context.Context, speakeridentity.SaveInput) (speakeridentity.State, error) {
		saves++
		return speakeridentity.State{}, nil
	})
	res, _, err := fn(ctx, nil, &linkSpeakerPersonArgs{VideoID: video, SpeakerID: "speaker_0", Name: "Ashton", DryRun: true})
	if err != nil || saves != 0 {
		t.Fatalf("alias err=%v saves=%d", err, saves)
	}
	got := toolObject(t, res)
	if got["person_id"] != "ppp" || got["person"] != "PPP" || got["wrote"] != false {
		t.Fatalf("resolved %#v", got)
	}
	res, _, err = fn(ctx, nil, &linkSpeakerPersonArgs{VideoID: video, SpeakerID: "speaker_0", Name: "PPP", DryRun: true})
	if err != nil || saves != 0 {
		t.Fatalf("ambiguous err=%v saves=%d", err, saves)
	}
	if toolObject(t, res)["status"] != "ambiguous" {
		t.Fatalf("ambiguous %#v", toolObject(t, res))
	}
	missing := &memoryPeople{}
	fn = runLinkSpeakerPerson(missing, nil, nil, func(context.Context, speakeridentity.SaveInput) (speakeridentity.State, error) {
		saves++
		return speakeridentity.State{}, nil
	})
	if _, _, err = fn(ctx, nil, &linkSpeakerPersonArgs{VideoID: video, SpeakerID: "speaker_0", PersonID: "dddddddd-dddd-dddd-dddd-dddddddddddd", DryRun: true}); err == nil || !strings.Contains(err.Error(), "person not found") || saves != 0 {
		t.Fatalf("missing person %v saves=%d", err, saves)
	}
}

type memoryPeople struct {
	stubPeople
	roster      []people.Person
	pages       []people.WikiHit
	writes      int
	dry         []bool
	listCalls   int
	lastFilter  people.ListFilter
	mergeResult people.PersonMergeResult
	mergeCalls  int
}

func (m *memoryPeople) MergePeople(_ context.Context, fromID, intoID string, dry bool) (people.PersonMergeResult, error) {
	m.mergeCalls++
	result := m.mergeResult
	result.FromID, result.IntoID, result.DryRun = fromID, intoID, dry
	return result, nil
}

func (m *memoryPeople) List(_ context.Context, filter people.ListFilter) ([]people.Person, error) {
	m.listCalls++
	m.lastFilter = filter
	return m.roster, nil
}

func (m *memoryPeople) CreatorPages(context.Context) ([]people.WikiHit, error) {
	return m.pages, nil
}

func (m *memoryPeople) Get(_ context.Context, id string) (people.Person, error) {
	for _, person := range m.roster {
		if strings.EqualFold(person.ID, id) {
			return person, nil
		}
	}
	return people.Person{}, people.ErrUnknownPerson
}

func (m *memoryPeople) AddAlias(_ context.Context, id, alias string, offensive, dry bool) (people.Person, error) {
	idx, person, err := m.findPerson(id)
	if err != nil {
		return people.Person{}, err
	}
	m.dry = append(m.dry, dry)
	next := person
	next.Aliases = append([]people.Alias{}, person.Aliases...)
	found := false
	for i := range next.Aliases {
		if strings.EqualFold(strings.TrimSpace(next.Aliases[i].Name), strings.TrimSpace(alias)) {
			next.Aliases[i].Offensive = offensive
			found = true
			break
		}
	}
	if !found {
		next.Aliases = append(next.Aliases, people.Alias{Name: strings.TrimSpace(alias), Offensive: offensive})
	}
	if dry {
		return next, nil
	}
	m.writes++
	m.roster[idx] = next
	return next, nil
}

func (m *memoryPeople) RemoveAlias(_ context.Context, id, alias string, dry bool) (people.Person, error) {
	idx, person, err := m.findPerson(id)
	if err != nil {
		return people.Person{}, err
	}
	found := -1
	for i := range person.Aliases {
		if strings.EqualFold(strings.TrimSpace(person.Aliases[i].Name), strings.TrimSpace(alias)) {
			found = i
			break
		}
	}
	if found < 0 {
		return people.Person{}, people.ErrAliasNotFound
	}
	next := person
	next.Aliases = append([]people.Alias{}, person.Aliases[:found]...)
	next.Aliases = append(next.Aliases, person.Aliases[found+1:]...)
	m.dry = append(m.dry, dry)
	if dry {
		return next, nil
	}
	m.writes++
	m.roster[idx] = next
	return next, nil
}

func (m *memoryPeople) findPerson(id string) (int, people.Person, error) {
	for i, person := range m.roster {
		if strings.EqualFold(person.ID, id) {
			return i, person, nil
		}
	}
	return 0, people.Person{}, people.ErrUnknownPerson
}

func (m *memoryPeople) ApplyCreate(ctx context.Context, plan people.CreatePlan, dry bool) (people.Person, error) {
	m.dry = append(m.dry, dry)
	if !dry && plan.Write {
		m.writes++
	}
	return people.NewStore(nil).ApplyCreate(ctx, plan, true)
}

type stubPeople struct{}

func (stubPeople) List(context.Context, people.ListFilter) ([]people.Person, error) {
	return nil, nil
}
func (stubPeople) CreatorPages(context.Context) ([]people.WikiHit, error) { return nil, nil }
func (stubPeople) Get(context.Context, string) (people.Person, error) {
	return people.Person{}, people.ErrUnknownPerson
}
func (stubPeople) ApplyCreate(context.Context, people.CreatePlan, bool) (people.Person, error) {
	return people.Person{}, errors.New("write")
}
func (stubPeople) Update(context.Context, string, *string, []string, bool) (people.Person, error) {
	return people.Person{}, people.ErrUnknownPerson
}
func (stubPeople) AddAlias(context.Context, string, string, bool, bool) (people.Person, error) {
	return people.Person{}, people.ErrUnknownPerson
}
func (stubPeople) RemoveAlias(context.Context, string, string, bool) (people.Person, error) {
	return people.Person{}, people.ErrUnknownPerson
}
func (stubPeople) Merge(context.Context, string, string, bool) (people.MergeResult, error) {
	return people.MergeResult{}, errors.New("write")
}
func (stubPeople) LinkWiki(context.Context, string, string, bool) error {
	return people.ErrWikiNotFound
}
func (stubPeople) SetHomeCreator(context.Context, string, string, bool) error {
	return errors.New("creator not found")
}
func (stubPeople) LinkShow(context.Context, string, string, string, bool) (people.ShowLink, error) {
	return people.ShowLink{}, errors.New("write")
}
func (stubPeople) UnlinkShow(context.Context, string, string, string, bool) error {
	return errors.New("write")
}
func (stubPeople) Segments(context.Context, string, string) ([]people.Segment, error) {
	return nil, people.ErrUnknownPerson
}
func (stubPeople) ShowCast(context.Context, string) (people.ShowCast, error) {
	return people.ShowCast{}, people.ErrShowNotFound
}
