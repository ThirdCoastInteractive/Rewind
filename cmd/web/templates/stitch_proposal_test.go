package templates

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestAlternatePreview(t *testing.T) {
	var html strings.Builder
	if err := stitchPendingEdit().Render(t.Context(), &html); err != nil || strings.TrimSpace(html.String()) != "" {
		t.Fatal("unexpected pending edit", err)
	}
	id := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	plan := &stitch.AlternateCut{Project: id, Digest: strings.Repeat("a", 64), Summary: "Save the payoff", OverlapUS: 53400000}
	doc := stitch.Document{Segments: []stitch.Segment{{ID: "main", Type: "video", SourceInUS: 2000000, DurationUS: 98010000}}, Captions: []stitch.Caption{{SegmentID: "main", Text: "<script>joke</script>", StartUS: 75000000, EndUS: 76000000}}}
	ctx := WithAlternatePreview(t.Context(), AlternatePreview{Plan: plan, After: doc, Note: "<img>", OtherTitle: "Earlier cut"})
	if err := stitchPendingEdit().Render(ctx, &html); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Pending edit", "0:53.40", "1:38.01", "1:15.00", "Earlier cut", "&lt;img", "&lt;script", "/api/stitch/projects/" + id.String() + "/proposal", plan.Digest, "required"} {
		if !strings.Contains(html.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html.String(), "<script>") || strings.Contains(html.String(), " checked") || strings.Contains(html.String(), "name=\"operations\"") {
		t.Fatal("unsafe or preconfirmed edit")
	}
}
