package content

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestNormalizePersonName(t *testing.T) {
	if _, err := normalizePersonName("  "); err == nil {
		t.Fatal("blank name accepted")
	}
	got, err := normalizePersonName("  Ada  ")
	if err != nil || got != "Ada" {
		t.Fatalf("got %q err %v", got, err)
	}
	long := strings.Repeat("á", maxPersonNameRunes)
	if _, err := normalizePersonName(long); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizePersonName(long + "b"); err == nil {
		t.Fatal("over-long name accepted")
	}
}

func TestGroupPeopleDirectory(t *testing.T) {
	rows := []personDirectoryScan{
		{ID: "p1", Name: "Ada", CreatorID: "c-ada", CreatorName: "Ada", ShowID: "show-a", ShowName: "Show A", Role: "host"},
		{ID: "p1", Name: "Ada", CreatorID: "c-ada", CreatorName: "Ada", ShowID: "show-b", ShowName: "Show B", Role: "regular"},
		{ID: "p2", Name: "Bea", ShowID: "", ShowName: "", Role: ""},
	}
	got := groupPeopleDirectory(rows)
	if len(got) != 2 {
		t.Fatalf("people = %d", len(got))
	}
	if got[0].CreatorID != "c-ada" || got[0].CreatorName != "Ada" || len(got[0].Shows) != 2 {
		t.Fatalf("first person = %#v", got[0])
	}
	if got[0].Shows[0] != (templates.PersonShow{CreatorID: "show-a", Name: "Show A", Role: "host"}) {
		t.Fatalf("first show = %#v", got[0].Shows[0])
	}
	if got[1].ID != "p2" || got[1].CreatorID != "" || len(got[1].Shows) != 0 {
		t.Fatalf("second person = %#v", got[1])
	}
}

func TestPeoplePageRender(t *testing.T) {
	var buf bytes.Buffer
	err := templates.PeoplePage([]templates.PersonDirectory{{
		ID:          "11111111-1111-1111-1111-111111111111",
		Name:        "Ada",
		Aliases:     []string{"A. Lovelace"},
		WikiSlug:    "ada",
		CreatorID:   "22222222-2222-2222-2222-222222222222",
		CreatorName: "Ada Channel",
		Shows:       []templates.PersonShow{{CreatorID: "33333333-3333-3333-3333-333333333333", Name: "Show", Role: "host"}},
	}}, "", "henry").Render(context.Background(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		`action="/people"`,
		`Saved people and current video appearances.`,
		`class="people-gallery"`,
		`id="11111111-1111-1111-1111-111111111111"`,
		`href="/people"`,
		`>People</a>`,
		`href="/people/11111111-1111-1111-1111-111111111111"`,
		`Search people and aliases`,
		`0 videos`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %s", want)
		}
	}
}

func TestStitchSidebarRender(t *testing.T) {
	var buf bytes.Buffer
	err := templates.StitchWorkspace("proj", false, 0, 1280, 720, stitch.CaptionStyle{}, "", nil, nil, stitch.Timeline{}, "", "{}", stitch.Snapshot{}, nil, "", "", "", nil, "fixture-operation-key").Render(context.Background(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		`class="stitch-tab-scroll"`,
		`data-panel="edit"`,
		`data-tab="youtube"`,
		`data-list="segments"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %s", want)
		}
	}
	navStart := strings.Index(html, `<nav class="stitch-workspace-toolbar" aria-label="Stitch tools"`)
	if navStart < 0 {
		t.Fatal("workspace navigation missing")
	}
	navEnd := strings.Index(html[navStart:], `</nav>`)
	if navEnd < 0 {
		t.Fatal("workspace toolbar missing closing navigation tag")
	}
	toolbar := html[navStart : navStart+navEnd]
	if strings.Count(toolbar, `data-tab="`) != 6 || !strings.Contains(toolbar, `/thumbnail#thumbnail`) || !strings.Contains(toolbar, `data-tools-toggle`) {
		t.Fatal("expected all workspace tools and the inspector toggle in the toolbar")
	}
}

func TestPersonHubShowsCurrentEvidenceAndSeekLinks(t *testing.T) {
	var buf bytes.Buffer
	view := templates.PersonHub{ManagementLoaded: true, Person: templates.PersonDirectory{ID: "person", Name: "PPP", AliasDetails: []templates.PersonAlias{{Name: "public alias"}, {Name: "private slur", Offensive: true}}, HasVoice: true, VoiceEnabled: true, Usable: 2, Pending: 1, Stale: 1, Appearances: 2}, Page: 1, RefPage: 1, Videos: []templates.PersonVideo{{ID: "video", Title: "Episode", Speakers: []templates.PersonSpeaker{{Speaker: "speaker_0", Kind: "Manual", Start: 83.25, Starts: []float64{83.25, 89.5}, TalkSeconds: 48}, {Speaker: "speaker_1", Kind: "Voice match", Score: 0.84, Start: 98}}}}, References: []templates.PersonVoiceReference{{VideoID: "seed", Title: "Saved seed", Speaker: "speaker_0", State: "Usable", SpeechSeconds: 25.14, Enabled: true, Start: 1.25}}}
	if err := templates.PersonHubPage(view, "henry").Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`PPP`, `Matching on`, `Voice references`, `Manual`, `Voice match`, `0.84 similarity`, `href="/videos/video?t=83.25"`, `href="/videos/video?t=89.50"`, `+1 more appearances`, `href="/videos/video?t=98.00"`, `href="/videos/seed?t=1.25"`, `Saved seed`, `Usable`, `public alias`, `private slur`, `Match only`, `Add alias`, `Rename`} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("missing %s", want)
		}
	}
	for _, bad := range []string{`run-job`, `/voice-match`, `/redo-audio`} {
		if strings.Contains(buf.String(), bad) {
			t.Fatalf("people browsing added processing action %s", bad)
		}
	}
}

func TestPeoplePageURLRetainsFilterAcrossPagination(t *testing.T) {
	var buf bytes.Buffer
	view := templates.PeopleHub{Search: "search", Filter: "pending", Page: 2, More: true}
	if err := templates.PeopleHubPage(view, "", "henry").Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `href="/people?filter=pending&amp;page=3&amp;q=search"`) {
		t.Fatalf("pagination lost filter/search state: %s", buf.String())
	}
}

func TestPeopleHubDefersSecondaryPanels(t *testing.T) {
	var buf bytes.Buffer
	if err := templates.PeopleHubPage(templates.PeopleHub{Page: 1, FacePage: 1}, "", "henry").Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{"peopleFinderLoaded:false", "peopleFaceReviewLoaded:false", "/api/people/finder", "/api/people/face-review?faces_page=1"} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing deferred section marker %q", want)
		}
	}
	if strings.Contains(html, `id="face-review-title"`) || strings.Contains(html, "Search named people") {
		t.Fatal("face review content should load only after its section opens")
	}
}
func TestPeopleHubRendersExistingFaceAssignmentActions(t *testing.T) {
	var buf bytes.Buffer
	view := templates.PeopleHub{
		People:            []templates.PersonDirectory{{ID: "cluster", Name: ""}},
		FacePeople:        []templates.PersonDirectory{{ID: "person-1", Name: "Known Person"}},
		FacePeopleLimited: true,
		UnassignedFaces: []templates.UnassignedFaceReview{{
			ID: "face-1", VideoID: "video-1", VideoTitle: "Read only episode", Timestamp: 12.5,
			Score: 0.91, PreviewURL: "/api/faces/face-1/preview", PreviewAvailable: true, CanAssign: false,
		}, {
			ID: "face-2", VideoID: "video-2", VideoTitle: "Writable episode", Timestamp: 28,
			Score: 0.88, PreviewURL: "/api/faces/face-2/preview", CanAssign: true,
		}},
		Page: 1,
	}
	if err := templates.PeopleFaceReviewFragment(view).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		"Unassigned face detections", "This page does not start scans.",
		`src="/api/faces/face-1/preview"`, `action="/api/faces/face-2"`,
		`value="person-1">Known Person`, "Assign face", "Dismiss detection",
		"View only. You can review this face", "Load face preview", "Search named people",
		"/people/face-options?face_id=face-2", "first 100 directory entries",
		"Writable episode", "Detection score 0.88",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q in rendered people page", want)
		}
	}
	for _, forbidden := range []string{"/api/face-index-selection"} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("face review unexpectedly exposes processing action %q", forbidden)
		}
	}
	if strings.Contains(html, `id="face-assign-face-1"`) || strings.Contains(html, `id="face-dismiss-face-1"`) {
		t.Fatalf("read-only face exposed assignment controls: %s", html)
	}
}

func TestPeopleHubRendersLinkedFaceReviewAndPreservesFilter(t *testing.T) {
	var buf bytes.Buffer
	view := templates.PeopleHub{
		People:             []templates.PersonDirectory{{ID: "123e4567-e89b-12d3-a456-426614174000", Name: "Known Person"}},
		FaceFilterPersonID: "123e4567-e89b-12d3-a456-426614174000", FaceFilterPersonName: "Known Person",
		UnassignedFaces:     []templates.UnassignedFaceReview{{ID: "face-1", VideoID: "video-1", VideoTitle: "Episode", Timestamp: 4, CanAssign: true}},
		MoreUnassignedFaces: true, FacePage: 1, Page: 1,
	}
	if err := templates.PeopleFaceReviewFragment(view).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		"Faces linked to Known Person", "Clear person filter and review unassigned faces",
		`href="/people#face-review-title"`,
		"Clear person filter and review unassigned faces",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q from linked face review page", want)
		}
	}
}

func TestFaceReviewFiltersDeniedVideosAndChecksEachVideoOnce(t *testing.T) {
	var allowedVideo, deniedVideo pgtype.UUID
	if err := allowedVideo.Scan("00000000-0000-0000-0000-000000000001"); err != nil {
		t.Fatal(err)
	}
	if err := deniedVideo.Scan("00000000-0000-0000-0000-000000000002"); err != nil {
		t.Fatal(err)
	}
	var first, second, deniedFace pgtype.UUID
	_ = first.Scan("00000000-0000-0000-0000-000000000011")
	_ = second.Scan("00000000-0000-0000-0000-000000000012")
	_ = deniedFace.Scan("00000000-0000-0000-0000-000000000013")
	calls := map[string]int{}
	got, more, err := filterUnassignedFaceReview([]faceReviewCandidate{
		{id: first, video: allowedVideo, title: "Allowed", preview: true},
		{id: second, video: allowedVideo, title: "Also allowed"},
		{id: deniedFace, video: deniedVideo, title: "Denied"},
	}, func(id pgtype.UUID) (faceReviewAccess, error) {
		key := uuidText(id)
		calls[key]++
		if key == uuidText(allowedVideo) {
			return faceReviewAccess{read: true, write: false}, nil
		}
		return faceReviewAccess{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if more || len(got) != 2 || got[0].VideoTitle != "Allowed" || got[1].VideoTitle != "Also allowed" || got[0].CanAssign || got[1].CanAssign || !got[0].PreviewAvailable || got[1].PreviewAvailable {
		t.Fatalf("visible review rows = %#v, more=%v", got, more)
	}
	if calls[uuidText(allowedVideo)] != 1 || calls[uuidText(deniedVideo)] != 1 {
		t.Fatalf("video permission checks = %#v; expected one per video", calls)
	}
}

func TestFaceReviewSeesPreviewMarkedWhileCheckingAccess(t *testing.T) {
	var video, id pgtype.UUID
	if err := video.Scan("00000000-0000-0000-0000-000000000021"); err != nil {
		t.Fatal(err)
	}
	if err := id.Scan("00000000-0000-0000-0000-000000000022"); err != nil {
		t.Fatal(err)
	}
	candidates := []faceReviewCandidate{{id: id, video: video, title: "Allowed"}}
	got, more, err := filterUnassignedFaceReview(candidates, func(pgtype.UUID) (faceReviewAccess, error) {
		candidates[0].preview = true
		return faceReviewAccess{read: true, write: false}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if more || len(got) != 1 || !got[0].PreviewAvailable {
		t.Fatalf("preview marked during access was dropped: %#v more=%v", got, more)
	}
}

func TestFaceReviewPaginationDoesNotLeakNextRawCandidate(t *testing.T) {
	var video pgtype.UUID
	if err := video.Scan("00000000-0000-0000-0000-000000000099"); err != nil {
		t.Fatal(err)
	}
	candidates := make([]faceReviewCandidate, 25)
	for i := range candidates {
		var id pgtype.UUID
		if err := id.Scan(fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)); err != nil {
			t.Fatal(err)
		}
		candidates[i] = faceReviewCandidate{id: id, video: video, title: fmt.Sprintf("candidate %02d", i+1)}
	}
	got, more, err := filterUnassignedFaceReview(candidates, func(pgtype.UUID) (faceReviewAccess, error) {
		return faceReviewAccess{read: true, write: false}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !more || len(got) != 24 || got[23].VideoTitle != "candidate 24" {
		t.Fatalf("page leaked or lost raw candidate: count=%d more=%v last=%#v", len(got), more, got[len(got)-1])
	}
}

func TestPersonMergePickerUsesNamesAndShowsPreviewCounts(t *testing.T) {
	var buf bytes.Buffer
	view := templates.PersonHub{
		Person:      templates.PersonDirectory{ID: "source-id", Name: "Source"},
		MergeSearch: "kept", MergeOptions: []templates.PersonDirectory{{ID: "target-id", Name: "Kept Person"}},
		MergeResult: &templates.PersonMergeSummary{TargetID: "target-id", TargetName: "Kept Person", Aliases: 2, VoiceReferences: 3, ReferenceConflicts: 1},
	}
	if err := templates.PersonMergePanel(view).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Find the person to keep", "Search people by name or alias", `value="target-id"`, "Kept Person", "Preview merge", "2 aliases", "3 voice references", "1 ranges", "Merge into Kept Person"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("merge picker missing %q: %s", want, buf.String())
		}
	}
	for _, wrong := range []string{"selector:'#person-merge'", "selector: '#person-merge'"} {
		if strings.Contains(buf.String(), wrong) {
			t.Fatalf("form submission selector points away from the submitting form (%q): %s", wrong, buf.String())
		}
	}
}

func TestPersonEditFragmentsKeepInputsOnValidationError(t *testing.T) {
	var header, aliases bytes.Buffer
	view := templates.PersonHub{Person: templates.PersonDirectory{ID: "p", Name: "Current", EditName: "Bad Input", EditNameSet: true, EditNotice: "name is too long", AliasNotice: "invalid alias", AliasInput: "Alias draft", AliasOffensive: true}}
	if err := templates.PersonHeader(view).Render(context.Background(), &header); err != nil {
		t.Fatal(err)
	}
	if err := templates.PersonAliasEditor(view.Person).Render(context.Background(), &aliases); err != nil {
		t.Fatal(err)
	}
	for _, pair := range []struct{ got, want string }{{header.String(), `value="Bad Input"`}, {header.String(), "name is too long"}, {aliases.String(), `value="Alias draft"`}, {aliases.String(), "invalid alias"}, {aliases.String(), `checked="true"`}} {
		if !strings.Contains(pair.got, pair.want) {
			t.Fatalf("missing %q in %s", pair.want, pair.got)
		}
	}
	for _, fragment := range []string{header.String(), aliases.String()} {
		if strings.Contains(fragment, "selector:") || !strings.Contains(fragment, "contentType:'form'") {
			t.Fatalf("form action must submit its closest form, got: %s", fragment)
		}
	}
	view.Person.EditName = ""
	header.Reset()
	if err := templates.PersonHeader(view).Render(context.Background(), &header); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(header.String(), `value=""`) {
		t.Fatalf("blank invalid rename input was not preserved: %s", header.String())
	}
}

func TestPersonTurnStartsUsesActualFirstOccurrence(t *testing.T) {
	got := personTurnStarts([]byte(`[{"speaker":"a","start":9},{"speaker":"a","start":2.25},{"speaker":"b"},{"speaker":"c","start":-1}]`))
	if got["a"] != 2.25 || len(got) != 1 {
		t.Fatalf("unexpected starts %#v", got)
	}
	if firstPersonTurn(nil, "missing") != -1 {
		t.Fatal("missing timing invented a zero-second appearance")
	}
}

func TestPeopleDirectoryShowsPublicAliasesAndReviewCounts(t *testing.T) {
	var buf bytes.Buffer
	view := templates.PeopleHub{Page: 1, People: []templates.PersonDirectory{{ID: "p", Name: "Host", Aliases: []string{"Public"}, AliasDetails: []templates.PersonAlias{{Name: "offensive private term", Offensive: true}}, ReviewCount: 3, Shows: []templates.PersonShow{{Name: "Show", Role: "host"}}}}}
	if err := templates.PeopleDirectoryGrid(view).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	for _, want := range []string{`Host`, `0 videos`, `Hide person`} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "offensive private term") {
		t.Fatalf("offensive alias displayed: %s", got)
	}
}

func TestPersonTurnDurationsSumsSpeakerTime(t *testing.T) {
	got := personTurnDurations([]byte(`[{"speaker":"a","start":1,"end":3.5},{"speaker":"a","start":5,"end":8},{"speaker":"b","start":2,"end":2}]`))
	if got["a"] != 5.5 || got["b"] != 0 {
		t.Fatalf("unexpected durations %#v", got)
	}
}

func TestPeopleDirectorySortPrioritizesVideoCountAndNamedZeroPeople(t *testing.T) {
	rows := []templates.PersonDirectory{
		{ID: "u2", Name: "", Appearances: 9},
		{ID: "n0", Name: "Zero", Appearances: 0},
		{ID: "n3", Name: "Andy", Appearances: 3},
		{ID: "n4", Name: "Ada", Appearances: 3},
		{ID: "u1", Name: "", Appearances: 12},
	}
	sortPeopleDirectory(rows)
	want := []string{"n4", "n3", "n0", "u1", "u2"}
	for i, id := range want {
		if rows[i].ID != id {
			t.Fatalf("sorted[%d]=%s, want %s (rows=%#v)", i, rows[i].ID, id, rows)
		}
	}
}

func TestHiddenPersonCardSupportsProfileAndRestore(t *testing.T) {
	var buf bytes.Buffer
	view := templates.PeopleHub{People: []templates.PersonDirectory{{ID: "hidden-id", Name: "Hidden", Hidden: true}}, Filter: "hidden", Page: 1}
	if err := templates.PeopleDirectoryGrid(view).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`href="/people/hidden-id?hidden=1"`, `action="/people/hidden-id/visibility"`, `value="false"`, `Restore person`} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("hidden card missing %q: %s", want, buf.String())
		}
	}
}

func TestPeopleGalleryRequestsOnlyAssignedPortraitCandidates(t *testing.T) {
	var buf bytes.Buffer
	view := templates.PeopleHub{People: []templates.PersonDirectory{{ID: "without-face", Name: "No face", PortraitURL: ""}, {ID: "with-face", Name: "Has face", PortraitAvailable: true, PortraitURL: "/api/people/with-face/representative"}}, Page: 1}
	if err := templates.PeopleDirectoryGrid(view).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	if strings.Contains(html, `src="/api/people/without-face/representative"`) || !strings.Contains(html, `src="/api/people/with-face/representative"`) {
		t.Fatalf("portrait request candidates were not respected: %s", html)
	}
}

func TestPeopleDirectoryNamesRenderBeforePortraitBatch(t *testing.T) {
	var buf bytes.Buffer
	view := templates.PeopleHub{Page: 1, Search: "Ada", Filter: "pending", People: []templates.PersonDirectory{{ID: "person-1", Name: "Ada", Appearances: 4}}}
	if err := templates.PeopleDirectoryGrid(view).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		"Ada",
		"4 videos",
		`id="people-directory-details"`,
		`aria-busy="true"`,
		`data-on-intersect__once=`,
		`/people/directory-details?`,
		"page=1",
		"filter=pending",
		">Retry</button>",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q in %s", want, html)
		}
	}
	if strings.Contains(html, "/api/people/person-1/representative") {
		t.Fatalf("portrait request ran before the batch: %s", html)
	}
	buf.Reset()
	view.DirectoryPortraits = true
	view.People[0].PortraitAvailable = true
	view.People[0].PortraitURL = "/api/people/person-1/representative"
	if err := templates.PeopleDirectoryGrid(view).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	loaded := buf.String()
	if strings.Contains(loaded, "people-directory-details") || !strings.Contains(loaded, `src="/api/people/person-1/representative"`) {
		t.Fatalf("portrait batch did not replace the loader: %s", loaded)
	}
}

func TestPeopleDirectoryDetailsErrorRetriesWithoutReplacingNames(t *testing.T) {
	var buf bytes.Buffer
	action := templates.PeopleDirectoryDetailsAction(templates.PeopleHub{Page: 2, Filter: "pending", Search: "Ada"})
	if err := templates.PeopleDirectoryDetailsError(action).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := strings.ReplaceAll(buf.String(), "&#39;", "'")
	for _, want := range []string{`id="people-directory-details"`, "Could not load portraits for this page.", "Try again", "/people/directory-details?", "page=2", "filter=pending"} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q in %s", want, html)
		}
	}
	if strings.Contains(html, `id="people-grid"`) {
		t.Fatalf("error fragment includes the directory grid: %s", html)
	}
}

func TestPeopleDirectoryPageQueryIsBounded(t *testing.T) {
	sql, err := db.NamedQuery("PeopleDirectoryPage")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"assigned_observations AS MATERIALIZED", "assigned_faces AS MATERIALIZED", "LIMIT", "OFFSET", "ORDER BY (btrim(p.name) <> '') DESC"} {
		if !strings.Contains(sql, want) {
			t.Fatalf("directory page query missing %s", want)
		}
	}
	if strings.Contains(sql, "array_agg") || strings.Contains(sql, "candidate_reviews") {
		t.Fatal("directory page query still builds the full directory aggregate")
	}
	portraits, err := db.NamedQuery("PeopleDirectoryPortraits")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(portraits, "LIMIT 101") || !strings.Contains(portraits, "person_ids") {
		t.Fatalf("portrait query is unbounded: %s", portraits)
	}
}
