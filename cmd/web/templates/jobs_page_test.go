package templates

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func jobPageRow(t *testing.T, id, url, status, kind string, at time.Time) *db.ListRecentDownloadJobsRow {
	t.Helper()
	var uid pgtype.UUID
	if err := uid.Scan(id); err != nil {
		t.Fatal(err)
	}
	return &db.ListRecentDownloadJobsRow{
		ID:        uid,
		URL:       url,
		Status:    db.JobStatus(status),
		Kind:      kind,
		CreatedAt: pgtype.Timestamptz{Time: at, Valid: true},
	}
}

func renderJobs(t *testing.T, rows []*db.ListRecentDownloadJobsRow) string {
	t.Helper()
	var out bytes.Buffer
	if err := JobsList(rows).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestSucceededJobDoesNotRenderRetry(t *testing.T) {
	when := time.Date(2026, 10, 16, 22, 47, 0, 0, time.UTC)
	html := renderJobs(t, []*db.ListRecentDownloadJobsRow{
		jobPageRow(t, "11111111-1111-1111-1111-111111111111", "https://twitter.com/Breaking911/status/2009472976463495257?s=20", "succeeded", "video", when),
		jobPageRow(t, "22222222-2222-2222-2222-222222222222", "https://x.com/Breaking911/status/2009472976463495257", "succeeded", "video", when.Add(-time.Hour)),
	})
	if regexp.MustCompile(`(?i)<button[^>]*>\s*Retry\s*</button>`).MatchString(html) {
		t.Fatal("succeeded status rendered a Retry control")
	}
	if !regexp.MustCompile(`(?i)<button[^>]*>\s*Re-run\s*</button>`).MatchString(html) {
		t.Fatal("succeeded status missing Re-run")
	}
	if !strings.Contains(html, "btn-secondary") || !strings.Contains(html, "force=true") || !strings.Contains(html, "confirm(") {
		t.Fatal("Re-run must be secondary, confirmed, and send force=true")
	}
	if strings.Count(html, "job-card-") != 1 {
		t.Fatalf("duplicate x.com rows were not collapsed:\n%s", html)
	}
	if !strings.Contains(html, "×2") {
		t.Fatal("collapsed rows missing ×N count")
	}
	if !strings.Contains(html, "5:47 PM CDT") {
		t.Fatalf("time missing Chicago zone label: %s", html)
	}
	if !strings.Contains(html, "CDT") || !strings.Contains(html, "title=") {
		t.Fatal("absolute time tooltip missing zone")
	}
}

func TestFailedJobStillRendersRetry(t *testing.T) {
	when := time.Date(2026, 10, 16, 22, 47, 0, 0, time.UTC)
	html := renderJobs(t, []*db.ListRecentDownloadJobsRow{
		jobPageRow(t, "33333333-3333-3333-3333-333333333333", "https://x.com/foo/status/9", "failed", "video", when),
	})
	if !regexp.MustCompile(`(?i)<button[^>]*>\s*Retry\s*</button>`).MatchString(html) {
		t.Fatal("failed status missing Retry")
	}
	if strings.Contains(html, "Re-run") || strings.Contains(html, "force=true") {
		t.Fatal("failed status should not offer Re-run")
	}
}

func TestCollapseJobRowsKeepsKindSeparate(t *testing.T) {
	when := time.Date(2026, 10, 16, 22, 47, 0, 0, time.UTC)
	rows := collapseJobRows([]*db.ListRecentDownloadJobsRow{
		jobPageRow(t, "11111111-1111-1111-1111-111111111111", "https://twitter.com/foo/status/1?s=1", "succeeded", "video", when),
		jobPageRow(t, "22222222-2222-2222-2222-222222222222", "https://x.com/foo/status/1", "failed", "video", when.Add(-time.Minute)),
		jobPageRow(t, "33333333-3333-3333-3333-333333333333", "https://x.com/foo/status/1", "queued", "metadata", when),
	})
	if len(rows) != 2 {
		t.Fatalf("groups = %d, want 2", len(rows))
	}
	if rows[0].DuplicateCount != 2 || rows[0].Kind != "video" {
		t.Fatalf("video group = %+v", rows[0])
	}
	if rows[1].Kind != "metadata" || rows[1].DuplicateCount != 1 {
		t.Fatalf("metadata group = %+v", rows[1])
	}
}
