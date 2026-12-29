package main

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestRecentVisualEnqueueDoesNotRequireBackfill(t *testing.T) {
	origRecent := listRecentVisualCandidateIDs
	origArchive := listArchiveVisualCandidateIDs
	t.Cleanup(func() {
		listRecentVisualCandidateIDs = origRecent
		listArchiveVisualCandidateIDs = origArchive
	})
	var recent, archive int
	want := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	listRecentVisualCandidateIDs = func(context.Context, *db.DatabaseConnection) ([]pgtype.UUID, error) {
		recent++
		return []pgtype.UUID{want}, nil
	}
	listArchiveVisualCandidateIDs = func(context.Context, *db.DatabaseConnection) ([]pgtype.UUID, error) {
		archive++
		return []pgtype.UUID{{Bytes: [16]byte{2}, Valid: true}}, nil
	}

	ids, err := listVisualEnqueueIDs(context.Background(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if recent != 1 || archive != 0 || len(ids) != 1 || ids[0] != want {
		t.Fatalf("backfill off recent=%d archive=%d ids=%v", recent, archive, ids)
	}
	if !strings.Contains(recentVisualCandidateSQL, "interval '7 days'") || !strings.Contains(recentVisualCandidateSQL, "visual_index_sets") {
		t.Fatal("recent visual enqueue must include files from the last 7 days and files with no visual index")
	}

	recent, archive = 0, 0
	ids, err = listVisualEnqueueIDs(context.Background(), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if recent != 0 || archive != 1 || len(ids) != 1 || ids[0].Bytes[0] != 2 {
		t.Fatalf("backfill on recent=%d archive=%d ids=%v", recent, archive, ids)
	}
}
