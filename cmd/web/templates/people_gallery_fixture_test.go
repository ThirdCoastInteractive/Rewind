package templates

import (
	"bytes"
	"context"
	"os"
	"testing"
)

// TestPeopleGalleryBrowserFixture emits database-free gallery and profile
// pages for offline browser review.
func TestPeopleGalleryBrowserFixture(t *testing.T) {
	people := []PersonDirectory{
		{ID: "00000000-0000-0000-0000-000000000101", Name: "Ada Example", Appearances: 6, PortraitAvailable: true, PortraitURL: "/api/people/00000000-0000-0000-0000-000000000101/representative"},
		{ID: "00000000-0000-0000-0000-000000000102", Name: "Zero Example", Appearances: 0},
		{ID: "00000000-0000-0000-0000-000000000103", Appearances: 3},
	}
	page := PeopleHub{People: people, MergeOptions: people, Page: 1, BatchMerge: PersonBatchMergeView{People: people}}
	if target := os.Getenv("PEOPLE_GALLERY_FIXTURE"); target != "" {
		writeGalleryFixture(t, target, page, "")
	}
	if target := os.Getenv("PEOPLE_GALLERY_ERROR_FIXTURE"); target != "" {
		writeGalleryFixture(t, target, page, "Enter a valid name of 80 characters or fewer.")
	}
	if target := os.Getenv("PEOPLE_PROFILE_FIXTURE"); target != "" {
		profile := PersonHub{
			Person: PersonDirectory{ID: people[0].ID, Name: people[0].Name, Appearances: 2}, Page: 1, RefPage: 1, MergeOpen: true, MergeTarget: people[2].ID, MergeOptions: people[:2], PossibleMatches: []PersonMergeCandidateGroup{{Model: "fixture", Candidates: []PersonMergeCandidate{{Person: people[2], Distance: 0.12}}}}, MergeResult: &PersonMergeSummary{TargetID: people[2].ID, TargetName: personMergeOptionLabel(people[2]), DryRun: true},
			Videos: []PersonVideo{{ID: "00000000-0000-0000-0000-000000000301", Title: "Fixture appearance", Speakers: []PersonSpeaker{
				{Speaker: "speaker_0", Kind: "Manual", Starts: []float64{12.5, 48, 133, 240, 301, 387, 421, 498, 552, 630, 718, 811}},
				{Speaker: "Face observation", Kind: "Face", Start: 75, ObservationID: "00000000-0000-0000-0000-000000000401", Assignment: "confirmed"},
			}}},
		}
		var output bytes.Buffer
		if err := PersonHubPage(profile, "Gallery preview").Render(context.Background(), &output); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, output.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv("PEOPLE_GALLERY_FIXTURE") == "" && os.Getenv("PEOPLE_GALLERY_ERROR_FIXTURE") == "" && os.Getenv("PEOPLE_PROFILE_FIXTURE") == "" {
		t.Skip("set a PEOPLE_*_FIXTURE path to render a browser fixture")
	}
}

func writeGalleryFixture(t *testing.T, target string, view PeopleHub, notice string) {
	t.Helper()
	var output bytes.Buffer
	if err := PeopleHubPage(view, notice, "Gallery preview").Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, output.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPersonMergeOptionLabelShowsUnnamedAndSingularCounts(t *testing.T) {
	if got := personMergeOptionLabel(PersonDirectory{Name: "Ada", Appearances: 1}); got != "Ada · 1 video" {
		t.Fatalf("named option label = %q", got)
	}
	if got := personMergeOptionName(PersonDirectory{ID: "00000000-0000-0000-0000-000000000103"}); got != "Unnamed person · 000103" {
		t.Fatalf("unnamed option identity = %q", got)
	}
	if got := personMergeOptionLabel(PersonDirectory{Appearances: 3}); got != "Unnamed person · 3 videos" {
		t.Fatalf("unnamed option label = %q", got)
	}
}

func TestPersonOptionLabelUsesIDForUnnamedRecords(t *testing.T) {
	if got := personOptionLabel("Named person", "00000000-0000-0000-0000-000000000111"); got != "Named person" {
		t.Fatalf("named label = %q", got)
	}
	if got := personOptionLabel("  ", "00000000-0000-0000-0000-000000000222"); got != "Unnamed person · 000222" {
		t.Fatalf("unnamed label = %q", got)
	}
}
