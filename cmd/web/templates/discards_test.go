package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/internal/discard"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchEditorSegmentsShowsDiscardReasonAndAuthor(t *testing.T) {
	projectID, sourceID := uuid.NewString(), uuid.New()
	ctx := WithDiscardRecords(context.Background(), []discard.Record{{
		ID: uuid.New(), Item: discard.Item{Type: "segment", ItemIdentity: projectID + "#seg-a", SourceVideoID: sourceID, Reason: "bad framing", AuthorName: "editor"},
		CreatedAt: time.Date(2026, 10, 19, 12, 30, 0, 0, time.UTC),
	}})
	var out bytes.Buffer
	doc := stitch.Document{Segments: []stitch.Segment{{ID: "seg-a", Type: "video", VideoID: sourceID.String(), Text: "Interview", DurationUS: 2_000_000}}}
	if err := StitchEditorSegments(projectID, 1, doc, false).Render(ctx, &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"opacity-40 grayscale", "Discarded: bad framing", "editor", "2026-10-19 12:30", "Restore segment"} {
		if !strings.Contains(html, want) {
			t.Errorf("render missing %q", want)
		}
	}
}

func TestDiscardPanelRequiresReasonInRenderedForm(t *testing.T) {
	var out bytes.Buffer
	if err := DiscardPanel(uuid.NewString(), nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, `name="reason" required`) {
		t.Fatal("discard form does not require a reason")
	}
}
