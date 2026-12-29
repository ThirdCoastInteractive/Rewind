package content

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/youtube"
)

func TestFormatCoverageRanges(t *testing.T) {
	if got := formatCoverageRanges("{[10000000,62000000)}"); got != "0:10–1:02" {
		t.Fatalf("ranges = %q", got)
	}
	if got := formatCoverageRanges(""); got != "" {
		t.Fatalf("empty ranges = %q", got)
	}
}

func TestApprovedPublishFacts(t *testing.T) {
	now := time.Date(2026, 11, 11, 18, 0, 0, 0, time.UTC)
	project := pgtype.UUID{}
	if err := project.Scan("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	video := pgtype.UUID{}
	if err := video.Scan("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"); err != nil {
		t.Fatal(err)
	}
	rows := []*db.ListStitchReviewApprovedRow{{ID: project}}
	holds := []*db.ListApprovedYouTubeHoldsRow{{
		ProjectID: project, Status: "unknown", YoutubeVideoID: "yt-maybe",
		UpdatedAt: pgtype.Timestamptz{Time: now.Add(-48 * time.Hour), Valid: true},
	}}
	spans := []*db.ListApprovedSourceSpansRow{{
		ProjectID: project, VideoID: video, VideoTitle: "Show", Coverage: "{[10000000,62000000)}",
	}}
	when := now.Add(2 * time.Hour)
	times := []*db.ListApprovedCalendarTimesRow{{
		ProjectID: project, PublishAt: pgtype.Timestamptz{Time: when, Valid: true},
	}}
	facts := approvedPublishFacts(rows, holds, spans, times, now)
	fact := facts[stitchReviewUUID(project)]
	if fact.State != youtube.StateNeedsReconciliation || !fact.Reconcile || fact.Hint != "yt-maybe" || fact.Source != "Show 0:10–1:02" || fact.Age != "2d" || fact.When == "" {
		t.Fatalf("fact = %#v", fact)
	}
}
