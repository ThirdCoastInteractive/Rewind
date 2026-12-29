package creator_api

import (
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/labstack/echo/v4"

	"thirdcoast.systems/rewind/internal/creatorlink"
	"thirdcoast.systems/rewind/internal/creators"
)

func TestManagementSignalsRejectMalformedSearchInsteadOfListingEverything(t *testing.T) {
	c := echo.New().NewContext(httptest.NewRequest("GET", "/api/creators/index?datastar=%7Bbroken", nil), httptest.NewRecorder())
	if _, err := readManagementSignals(c); err == nil {
		t.Fatal("malformed search must produce feedback, not an empty query")
	}
}

func TestManagementSignalsDecodeDirectoryFilters(t *testing.T) {
	c := echo.New().NewContext(httptest.NewRequest("GET", `/api/creators/index?datastar=%7B%22creatorQuery%22%3A%22Quartering%22%2C%22creatorKind%22%3A%22standalone%22%2C%22creatorSort%22%3A%22videos%22%2C%22creatorPage%22%3A2%7D`, nil), httptest.NewRecorder())
	sig, err := readManagementSignals(c)
	if err != nil || sig.Query != "Quartering" || sig.Kind != "standalone" || sig.Sort != "videos" || sig.Page != 2 {
		t.Fatalf("decoded filters = %#v, error = %v", sig, err)
	}
}

func TestWithoutSelectionRemovesOnlyActionMembers(t *testing.T) {
	selected := []creators.Selection{
		{ID: "channel-1", CreatorID: "creator-a", UpdatedAt: "v1"},
		{ID: "channel-2", CreatorID: "creator-a", UpdatedAt: "v2"},
		{ID: "channel-3", CreatorID: "", UpdatedAt: "v3"},
	}
	removed := []creators.Selection{
		{ID: "channel-1", CreatorID: "creator-a", UpdatedAt: "v1"},
		{ID: "channel-2", CreatorID: "creator-a", UpdatedAt: "v2"},
	}
	want := []creators.Selection{{ID: "channel-3", CreatorID: "", UpdatedAt: "v3"}}
	if got := withoutSelection(selected, removed); !reflect.DeepEqual(got, want) {
		t.Fatalf("withoutSelection() = %#v, want %#v", got, want)
	}
}

func TestOneCreatorSnapshotAllowsDifferentChannelVersions(t *testing.T) {
	selected := []creators.Selection{
		{ID: "channel-1", CreatorID: "creator-a", UpdatedAt: "v1"},
		{ID: "channel-2", CreatorID: "creator-a", UpdatedAt: "v2"},
	}
	id, _, err := oneCreatorSnapshot(selected)
	if err != nil {
		t.Fatalf("oneCreatorSnapshot() error = %v", err)
	}
	if id != "creator-a" {
		t.Fatalf("oneCreatorSnapshot() id = %q, want creator-a", id)
	}
}

func TestActiveTargetIDClearsRetiredCreatorAndKeepsActiveTarget(t *testing.T) {
	groups := []creators.Entry{
		{Kind: "creator", ID: "active", Name: "Active"},
		{Kind: "channel", ID: "channel-1", Name: "Standalone"},
	}
	if got := activeTargetID(groups, "retired"); got != "" {
		t.Fatalf("activeTargetID(retired) = %q, want cleared target", got)
	}
	if got := activeTargetID(groups, "active"); got != "active" {
		t.Fatalf("activeTargetID(active) = %q, want active", got)
	}
}

func TestSuggestionCombineInputCreatesCandidateDefaultName(t *testing.T) {
	candidate := &creatorlink.Candidate{
		Key:  "exact:one,two",
		Name: "Candidate Name",
		Channels: []creators.Channel{
			{ID: "one", UpdatedAt: "v1"},
			{ID: "two", UpdatedAt: "v2"},
		},
	}
	expected := []creators.Selection{{ID: "one", UpdatedAt: "v1"}, {ID: "two", UpdatedAt: "v2"}}
	input, destination, err := suggestionCombineInput(candidate, expected, "Candidate Name", "", "", "Candidate Name", nil)
	if err != nil {
		t.Fatal(err)
	}
	if input.Name != "Candidate Name" || input.CreatorID != "" || destination != "Candidate Name" {
		t.Fatalf("suggestion input = %#v, destination %q", input, destination)
	}
}

func TestSuggestionCombineInputTargetsExistingGroupAndKeepsItsSnapshot(t *testing.T) {
	candidate := &creatorlink.Candidate{
		Key:       "exact:one,two",
		Name:      "Candidate Name",
		CreatorID: "creator-1",
		Channels: []creators.Channel{
			{ID: "one", CreatorID: "creator-1", UpdatedAt: "v1"},
			{ID: "two", UpdatedAt: "v2"},
		},
	}
	expected := []creators.Selection{{ID: "one", CreatorID: "creator-1", UpdatedAt: "v1"}, {ID: "two", UpdatedAt: "v2"}}
	groups := []creators.Entry{
		{Kind: "channel", ID: "creator-1", Name: "Wrong row kind"},
		{Kind: "creator", ID: "creator-1", Name: "Existing Creator", UpdatedAt: "target-v3"},
	}
	input, destination, err := suggestionCombineInput(candidate, expected, "Candidate Name", "creator-1", "target-v3", "Existing Creator", groups)
	if err != nil {
		t.Fatal(err)
	}
	if input.CreatorID != "creator-1" || input.TargetUpdatedAt != "target-v3" || input.Name != "" {
		t.Fatalf("suggestion input = %#v", input)
	}
	if destination != "Existing Creator" {
		t.Fatalf("destination = %q", destination)
	}
}

func TestSuggestionCombineInputRejectsStaleAndForgedSnapshots(t *testing.T) {
	candidate := &creatorlink.Candidate{
		Key:  "exact:one,two",
		Name: "Candidate Name",
		Channels: []creators.Channel{
			{ID: "one", UpdatedAt: "v1"},
			{ID: "two", UpdatedAt: "v2"},
		},
	}
	cases := map[string][]creators.Selection{
		"stale version":    {{ID: "one", UpdatedAt: "old"}, {ID: "two", UpdatedAt: "v2"}},
		"missing member":   {{ID: "one", UpdatedAt: "v1"}},
		"duplicate member": {{ID: "one", UpdatedAt: "v1"}, {ID: "one", UpdatedAt: "v1"}},
		"extra member":     {{ID: "one", UpdatedAt: "v1"}, {ID: "two", UpdatedAt: "v2"}, {ID: "three", UpdatedAt: "v3"}},
	}
	for name, expected := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := suggestionCombineInput(candidate, expected, "Candidate Name", "", "", "Candidate Name", nil); err == nil {
				t.Fatal("suggestionCombineInput accepted an invalid snapshot set")
			}
		})
	}
	if _, _, err := suggestionCombineInput(candidate, []creators.Selection{{ID: "one", UpdatedAt: "v1"}, {ID: "two", UpdatedAt: "v2"}}, "Candidate Name", "", "", "Candidate Name", nil); err != nil {
		t.Fatalf("current exact snapshots rejected: %v", err)
	}
}

func TestSuggestionCombineInputRejectsChangedDisplayedDestination(t *testing.T) {
	candidate := &creatorlink.Candidate{
		Key:       "exact:one,two",
		Name:      "Candidate Name",
		CreatorID: "creator-1",
		Channels:  []creators.Channel{{ID: "one", CreatorID: "creator-1", UpdatedAt: "v1"}, {ID: "two", UpdatedAt: "v2"}},
	}
	expected := []creators.Selection{{ID: "one", CreatorID: "creator-1", UpdatedAt: "v1"}, {ID: "two", UpdatedAt: "v2"}}
	groups := []creators.Entry{{Kind: "creator", ID: "creator-1", Name: "Renamed Creator", UpdatedAt: "target-v4"}}
	if _, _, err := suggestionCombineInput(candidate, expected, "Candidate Name", "creator-1", "target-v3", "Existing Creator", groups); err == nil {
		t.Fatal("changed displayed destination should be rejected")
	}
}
