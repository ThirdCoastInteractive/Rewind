package templates

import (
	"bytes"
	"context"
	"os"
	"testing"
)

// TestPeopleFaceReviewBrowserFixture emits the actual people page template for
// the offline Playwright review. It is opt-in and never reads a database.
func TestPeopleFaceReviewBrowserFixture(t *testing.T) {
	target := os.Getenv("PEOPLE_FACE_REVIEW_FIXTURE")
	if target == "" {
		t.Skip("set PEOPLE_FACE_REVIEW_FIXTURE to render the offline browser fixture")
	}
	view := PeopleHub{
		Page: 1, FacePage: 1, FacePeopleLimited: true,
		People:     []PersonDirectory{{ID: "00000000-0000-0000-0000-000000000101", Name: "Known directory person"}, {ID: "00000000-0000-0000-0000-000000000102"}},
		FacePeople: []PersonDirectory{{ID: "00000000-0000-0000-0000-000000000101", Name: "Known directory person"}},
		UnassignedFaces: []UnassignedFaceReview{
			{ID: "00000000-0000-0000-0000-000000000201", VideoID: "00000000-0000-0000-0000-000000000301", VideoTitle: "Read-only episode", Timestamp: 12.5, Score: .91, PreviewURL: "/api/faces/00000000-0000-0000-0000-000000000201/preview", PreviewAvailable: true, CanAssign: false},
			{ID: "00000000-0000-0000-0000-000000000202", VideoID: "00000000-0000-0000-0000-000000000302", VideoTitle: "Episode awaiting review", Timestamp: 38, Score: .88, PreviewURL: "/api/faces/00000000-0000-0000-0000-000000000202/preview", CanAssign: true},
		},
	}
	var output bytes.Buffer
	if err := PeopleHubPage(view, "", "Preview").Render(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, output.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
