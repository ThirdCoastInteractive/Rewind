package watch_api

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestNormalizeCapture(t *testing.T) {
	media, err := normalizeCapture("  ")
	if err != nil || media != "media" {
		t.Fatalf("blank capture: %q %v", media, err)
	}
	catalog, err := normalizeCapture("Catalog")
	if err != nil || catalog != "catalog" {
		t.Fatalf("catalog capture: %q %v", catalog, err)
	}
	if _, err = normalizeCapture("both"); err == nil {
		t.Fatal("unknown capture was accepted")
	}
}

func TestResolveWatchEdit(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	kept := pgtype.Timestamptz{Time: now.Add(3 * time.Hour), Valid: true}
	schedule, next, err := resolveWatchEdit("@daily", "@daily", "", now, kept)
	if err != nil || schedule != "@daily" || !next.Time.Equal(kept.Time) {
		t.Fatalf("unchanged schedule = %+v %q %v", next, schedule, err)
	}

	schedule, next, err = resolveWatchEdit("@daily", "@hourly", "", now, kept)
	if err != nil || schedule != "@hourly" || !next.Time.After(now) {
		t.Fatalf("new schedule = %+v %q %v", next, schedule, err)
	}

	schedule, _, err = resolveWatchEdit("@daily", "custom", "30 4 * * 1-5", now, kept)
	if err != nil || schedule != "30 4 * * 1-5" {
		t.Fatalf("custom schedule = %q %v", schedule, err)
	}
	if _, _, err = resolveWatchEdit("@daily", "custom", "* * * * *", now, kept); err == nil {
		t.Fatal("every-minute cron was accepted")
	}
	if _, _, err = resolveWatchEdit("@daily", "custom", "", now, kept); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("blank custom cron: %v", err)
	}
}
