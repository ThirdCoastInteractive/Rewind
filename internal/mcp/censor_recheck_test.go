package mcp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCensorRecheckOldCueFallbackNeedsReexport(t *testing.T) {
	cue := []byte(`{"status":"ok","words_aligned":1,"words_cue_fallback":1}`)
	got := censorRecheckRowFrom("project", "export", cue)
	if !got.NeedsReexport || got.Reason != "cue_fallback" || got.ProjectID != "project" || got.ExportID != "export" {
		t.Fatalf("%#v", got)
	}
	got = censorRecheckRowFrom("project", "export", []byte(`{"status":"cue_fallback"}`))
	if !got.NeedsReexport || got.Reason != "cue_fallback" {
		t.Fatalf("status %#v", got)
	}
	clean := censorRecheckRowFrom("project", "clean", []byte(`{"status":"ok","enabled":true,"words_flagged":1,"spans":[{"start":1,"end":1.2,"word":"damn","kind":"word"}]}`))
	if clean.NeedsReexport || clean.Reason != "" {
		t.Fatalf("clean %#v", clean)
	}
	only := filterCensorRecheck([]censorRecheckRow{got, clean}, true)
	if len(only) != 1 || only[0].ExportID != "export" {
		t.Fatalf("only %#v", only)
	}
	all := filterCensorRecheck([]censorRecheckRow{got, clean}, false)
	if len(all) != 2 {
		t.Fatalf("all %#v", all)
	}
	if filtered := filterCensorRecheck(nil, true); filtered == nil || len(filtered) != 0 {
		t.Fatalf("nil %#v", filtered)
	}
}

func TestCensorRecheckSinceAndSnapshot(t *testing.T) {
	if _, err := parseCensorSince("yesterday"); err == nil {
		t.Fatal("accepted yesterday")
	}
	day, err := parseCensorSince("2026-10-17")
	if err != nil || day == nil || !day.Equal(time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("day %v %v", day, err)
	}
	stamp, err := parseCensorSince("2026-10-17T15:04:05Z")
	if err != nil || stamp == nil || stamp.Hour() != 15 {
		t.Fatalf("stamp %v %v", stamp, err)
	}
	doc, err := documentFromExportSnapshot([]byte(`{"document":{"title":"Show","segments":[{"id":"seg","type":"video","video_id":"vid","start_us":1}]}}`))
	if err != nil || doc.Title != "Show" || len(doc.Segments) != 1 || doc.Segments[0].VideoID != "vid" {
		t.Fatalf("doc %#v %v", doc, err)
	}
	plain, err := documentFromExportSnapshot([]byte(`{"title":"Plain","version":1}`))
	if err != nil || plain.Title != "Plain" {
		t.Fatalf("plain %#v %v", plain, err)
	}
}

func TestCensorRecheckRequiresAuth(t *testing.T) {
	_, _, err := censorRecheckExports(nil)(context.Background(), nil, &censorRecheckArgs{})
	if err == nil || err.Error() != "authentication required" {
		t.Fatalf("err=%v", err)
	}
	ctx := withToken(context.Background(), &db.APIToken{
		UserID: pgtype.UUID{Bytes: uuid.MustParse("44444444-4444-4444-4444-444444444444"), Valid: true},
		Scopes: []string{"mcp:read"},
	})
	_, _, err = censorRecheckExports(nil)(ctx, nil, &censorRecheckArgs{DryRun: boolPtr(false)})
	if !errors.Is(err, errNotFound) {
		t.Fatalf("err=%v", err)
	}
}

func TestDocumentFromExportSnapshotIgnoresEmpty(t *testing.T) {
	doc, err := documentFromExportSnapshot(nil)
	if err != nil || doc.Title != "" || len(doc.Segments) != 0 {
		t.Fatalf("%#v %v", doc, err)
	}
}
