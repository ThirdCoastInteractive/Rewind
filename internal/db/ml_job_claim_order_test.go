package db

import (
	"os"
	"strings"
	"testing"
)

// TestClaimMLJobFinishesFurtherTranscribeFirst locks the claim order that
// stops two caption jobs from alternating. Started transcription jobs come
// ahead of started background work, then started transcriptions, priority and duration bucket. Transcribe then prefers a numeric
// slice_end, largest first, and does not sort by updated_at. Other kinds keep
// the fresh updated_at order.
func TestClaimMLJobFinishesFurtherTranscribeFirst(t *testing.T) {
	t.Parallel()

	src, err := os.ReadFile("sql/queries/ml_job_queries.sql")
	if err != nil {
		t.Fatal(err)
	}
	sqlOrder := claimOrderBy(t, claimQueryText(t, string(src)))
	constOrder := claimOrderBy(t, claimMLJob)
	if sqlOrder != constOrder {
		t.Fatalf("ClaimMLJob ORDER BY differs\n--- sql ---\n%s\n--- const ---\n%s", sqlOrder, constOrder)
	}
	assertTranscribeClaimOrder(t, constOrder)
}

func TestClaimMLJobInteractiveRepairPreemptsStartedTranscribe(t *testing.T) {
	src, err := os.ReadFile("sql/queries/ml_job_queries.sql")
	if err != nil {
		t.Fatal(err)
	}
	order := claimOrderBy(t, claimMLJob)
	interactive := strings.Index(order, "CASE WHEN j.priority <= 40 THEN j.priority ELSE 0 END")
	started := strings.Index(order, "WHEN j.kind = 'transcribe'")
	if interactive < 0 || started < 0 || interactive >= started {
		t.Fatalf("interactive repair tier must precede started transcription progress:\n%s", order)
	}
	if !strings.Contains(string(src), "ORDER BY CASE WHEN j.priority <= 40 THEN 0 ELSE 1 END,\n             CASE WHEN j.priority <= 40 THEN j.priority ELSE 0 END,") {
		t.Fatal("SQL query does not order interactive jobs by ascending priority")
	}
}

func claimQueryText(t *testing.T, src string) string {
	t.Helper()
	const name = "-- name: ClaimMLJob :one"
	start := strings.Index(src, name)
	if start < 0 {
		t.Fatal("ClaimMLJob query missing")
	}
	rest := src[start+len(name):]
	if next := strings.Index(rest, "-- name:"); next >= 0 {
		rest = rest[:next]
	}
	return rest
}

func claimOrderBy(t *testing.T, query string) string {
	t.Helper()
	// ClaimMLJob has a preceding exhausted-row CTE with its own ORDER BY.
	// Check the final claim selector's ORDER BY, which is the one immediately
	// before its LIMIT 1.
	limit := strings.LastIndex(query, "LIMIT 1")
	if limit < 0 {
		t.Fatal("missing LIMIT 1")
	}
	i := strings.LastIndex(query[:limit], "ORDER BY")
	if i < 0 {
		t.Fatalf("missing ORDER BY in %s", query)
	}
	rest := query[i:]
	j := strings.Index(rest, "LIMIT 1")
	return strings.TrimSpace(rest[:j])
}

func assertTranscribeClaimOrder(t *testing.T, order string) {
	t.Helper()
	checks := []struct {
		name string
		part string
	}{
		{"interactive jobs stay ahead", "CASE WHEN j.priority <= 40 THEN 0 ELSE 1 END"},
		{"lower interactive priority first", "CASE WHEN j.priority <= 40 THEN j.priority ELSE 0 END"},
		{"started transcription", "WHEN j.kind = 'transcribe'"},
		{"aged background work", "j.priority >= 200 AND j.created_at <= NOW() - INTERVAL '30 minutes'"},
		{"priority", "j.priority,"},
		{"duration lane", "v.duration_seconds <= 5400"},
		{"no progress is 0", "THEN COALESCE((j.checkpoint->>'slice_end')::double precision, 0)"},
		{"slice desc", "END DESC,"},
		{"other kinds stay fresh-first", "CASE WHEN j.kind <> 'transcribe' AND j.priority <= 40 THEN j.updated_at END DESC NULLS LAST"},
		{"created_at", "j.created_at,"},
		{"id", "j.id"},
	}
	for _, guard := range []string{
		"jsonb_typeof(j.checkpoint) = 'object'",
		"jsonb_typeof(j.checkpoint->'slice_end') = 'number'",
		`(j.checkpoint->>'slice_end') ~ '^[0-9]{1,15}(\.[0-9]+)?$'`,
	} {
		if !strings.Contains(order, guard) {
			t.Fatalf("ORDER BY missing safe progress guard %q:\n%s", guard, order)
		}
	}
	prev := -1
	for _, check := range checks {
		at := strings.Index(order, check.part)
		if at < 0 {
			t.Fatalf("ORDER BY missing %s:\n%s", check.name, order)
		}
		if at <= prev {
			t.Fatalf("ORDER BY %s out of position:\n%s", check.name, order)
		}
		prev = at
	}
	if strings.Contains(order, "CASE WHEN j.priority <= 40 THEN j.updated_at END") {
		t.Fatal("transcribe must not sort by updated_at")
	}
	if strings.Contains(order, "j.priority DESC") {
		t.Fatal("a lower priority number must still be claimed first")
	}
}
