package templates

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"thirdcoast.systems/rewind/internal/db"
)

func TestCatalogStatusWords(t *testing.T) {
	if catalogStatusLabel("retry_wait") != "Waiting to retry" {
		t.Fatal(catalogStatusLabel("retry_wait"))
	}
	if catalogStatusLabel("running") != "Checking" {
		t.Fatal(catalogStatusLabel("running"))
	}
	if catalogStatusLabel("complete") != "Done" {
		t.Fatal(catalogStatusLabel("complete"))
	}
	if catalogStatusLabel("failed") != "Failed" {
		t.Fatal(catalogStatusLabel("failed"))
	}
	when := time.Date(2026, 1, 2, 15, 4, 0, 0, time.UTC)
	detail := catalogStatusDetail(&db.ListCatalogCrawlsForCreatorRow{
		Status:    "retry_wait",
		LastError: "rate limited",
		Attempts:  2,
		RetryAt:   pgtype.Timestamptz{Time: when, Valid: true},
	})
	for _, want := range []string{"rate limited", "Next try 2 Jan 2026, 15:04 UTC", "attempt 2"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("missing %q in %q", want, detail)
		}
	}
	if strings.Contains(detail, "of 5") || strings.Contains(detail, "max") {
		t.Fatalf("invented a max attempt: %q", detail)
	}
	failed := catalogStatusDetail(&db.ListCatalogCrawlsForCreatorRow{Status: "failed", LastError: "feed gone"})
	if failed != "feed gone" {
		t.Fatal(failed)
	}
}
