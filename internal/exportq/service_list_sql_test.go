package exportq

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestEventJobIDOmitsEmpty(t *testing.T) {
	if eventJobID("") != nil || eventJobID("  ") != nil {
		t.Fatal("empty job id must stay unset")
	}
	got := eventJobID("abc")
	if got == nil || *got != "abc" {
		t.Fatalf("job id = %v", got)
	}
}

func TestListSQLUsesStoredColumns(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	dir := filepath.Dir(file)
	src, err := os.ReadFile(filepath.Join(dir, "service.go"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	for _, banned := range []string{"stitch_export_is_short", "document_snapshot", "jsonb_array_elements"} {
		if i := strings.Index(text, banned); i >= 0 {
			t.Errorf("service.go still contains %s", banned)
		}
	}
	for _, match := range regexp.MustCompile(`NULLIF\(\$(\d+)(::[A-Za-z0-9_]+)?`).FindAllStringSubmatch(text, -1) {
		if match[2] != "::text" {
			t.Errorf("untyped NULLIF parameter: %s", match[0])
		}
	}
	for _, want := range []string{"j.is_short", "j.queue_orientation", "j.duration_seconds", "ANY($2::text[])", "j.id=$1::uuid", "j.id=$9::uuid", "WHERE id=$1::uuid", "WHERE id=$2::uuid"} {
		if !strings.Contains(text, want) {
			t.Errorf("service.go missing %s", want)
		}
	}
	eventSQL, err := os.ReadFile(filepath.Join(dir, "..", "db", "sql", "queries", "hand_internal_exportq_service.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(eventSQL), "NULLIF($1::text,'')::uuid") {
		t.Fatal("event insert lost the typed job id")
	}
	if !strings.Contains(string(eventSQL), "COALESCE(e.job_id::text, '')") {
		t.Fatal("recent events must scan a missing job id as an empty string")
	}

	claimSrc, err := os.ReadFile(filepath.Join(dir, "..", "db", "sql", "queries", "stitch_queries.sql"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(claimSrc)
	start := strings.Index(body, "-- name: FindAndLockPendingStitchJob")
	if start < 0 {
		t.Fatal("claim query missing")
	}
	rest := body[start:]
	end := strings.Index(rest, "-- name: UpdateStitchJobPID")
	if end < 0 {
		t.Fatal("claim query end missing")
	}
	claim := rest[:end]
	if !strings.Contains(claim, "CASE WHEN j.is_short THEN 0 ELSE 1 END") {
		t.Fatalf("claim SQL does not use j.is_short:\n%s", claim)
	}
	if strings.Contains(claim, "stitch_export_is_short") {
		t.Fatal("claim SQL still calls stitch_export_is_short")
	}
}

func TestListRejectsTruncatedJobID(t *testing.T) {
	_, err := (&Service{}).List(context.Background(), Actor{Admin: true}, ListOptions{ID: "936f47e2-0000"})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v", err)
	}
}
