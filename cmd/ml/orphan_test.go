package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

type memLease struct {
	row     db.MLProcessingLease
	status  string
	note    string
	blocked bool
	moved   bool
}

type memOrphans struct {
	rows   []memLease
	fail   bool
	unique []pgtype.UUID
}

func (m *memOrphans) ListProcessingMLLeases(context.Context) ([]db.MLProcessingLease, error) {
	if m.fail {
		return nil, errors.New("list failed")
	}
	out := make([]db.MLProcessingLease, 0, len(m.rows))
	for _, row := range m.rows {
		if row.status == "processing" {
			out = append(out, row.row)
		}
	}
	return out, nil
}

func (m *memOrphans) find(id pgtype.UUID) *memLease {
	for i := range m.rows {
		if m.rows[i].row.ID == id {
			return &m.rows[i]
		}
	}
	return nil
}

func (m *memOrphans) RequeueProcessingMLLease(_ context.Context, row db.MLProcessingLease, note string) (bool, error) {
	for _, id := range m.unique {
		if id == row.ID {
			return false, &pgconn.PgError{Code: "23505"}
		}
	}
	got := m.find(row.ID)
	if got == nil || got.status != "processing" || got.blocked || got.moved || got.row.LockedBy != row.LockedBy {
		return false, nil
	}
	got.status = "queued"
	got.note = note
	got.row.LockedBy = ""
	got.row.LockedAt = pgtype.Timestamptz{}
	return true, nil
}

func (m *memOrphans) MarkLostMLLease(_ context.Context, row db.MLProcessingLease, note string) error {
	got := m.find(row.ID)
	if got == nil || got.status != "processing" || got.moved || got.row.LockedBy != row.LockedBy {
		return nil
	}
	got.note = note
	return nil
}

func leaseAt(b byte, lockedBy string, at time.Time) db.MLProcessingLease {
	return db.MLProcessingLease{
		ID:       pgtype.UUID{Bytes: [16]byte{b}, Valid: true},
		VideoID:  pgtype.UUID{Bytes: [16]byte{b + 100}, Valid: true},
		Kind:     "diarize",
		LockedBy: lockedBy,
		LockedAt: pgtype.Timestamptz{Time: at, Valid: true},
	}
}

func TestOrphanedProcessingJobRequeuedOnStart(t *testing.T) {
	now := time.Date(2026, 10, 16, 22, 30, 0, 0, time.UTC)
	fresh := leaseAt(1, "ml-deadhost-diarize", now.Add(-time.Minute))
	live := leaseAt(2, "ml-livehost-diarize", now.Add(-time.Minute))
	store := &memOrphans{rows: []memLease{
		{row: fresh, status: "processing"},
		{row: live, status: "processing"},
	}}
	// Start has no live workers. A fresh lease is still the previous process.
	n, err := requeueOrphanedMLJobsOnStart(context.Background(), store, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("requeued %d, want 2", n)
	}
	for _, row := range store.rows {
		if row.status != "queued" || row.note != db.MLJobRequeuedNote || row.row.LockedBy != "" {
			t.Fatalf("orphan not requeued: %+v", row)
		}
	}

	// A later pass must not take a fresh lease away from a worker that is up.
	kept := leaseAt(3, "ml-livehost-diarize", now.Add(-time.Minute))
	stale := leaseAt(4, "ml-livehost-diarize", now.Add(-db.MLLeaseTTL-time.Second))
	empty := leaseAt(5, "", now.Add(-time.Minute))
	store = &memOrphans{rows: []memLease{
		{row: kept, status: "processing"},
		{row: stale, status: "processing"},
		{row: empty, status: "processing"},
	}}
	n, err = requeueOrphanedMLJobs(context.Background(), store, now, false)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("periodic requeued %d, want the stale lease and the empty locked_by", n)
	}
	if store.rows[0].status != "processing" || store.rows[0].note != "" {
		t.Fatalf("fresh live lease was taken: %+v", store.rows[0])
	}
	if store.rows[1].status != "queued" || store.rows[1].note != db.MLJobRequeuedNote {
		t.Fatalf("stale lease not requeued: %+v", store.rows[1])
	}
	if store.rows[2].status != "queued" || store.rows[2].note != db.MLJobRequeuedNote {
		t.Fatalf("empty locked_by not requeued: %+v", store.rows[2])
	}
}

func TestOrphanedProcessingJobMarkedLostWhenRequeueBlocked(t *testing.T) {
	now := time.Now()
	row := leaseAt(9, "ml-deadhost-diarize", now.Add(-time.Minute))
	store := &memOrphans{rows: []memLease{{row: row, status: "processing", blocked: true}}}
	n, err := requeueOrphanedMLJobsOnStart(context.Background(), store, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || store.rows[0].status != "processing" || store.rows[0].note != db.MLJobLostNote {
		t.Fatalf("blocked orphan = %+v n=%d", store.rows[0], n)
	}
}

func TestOrphanRequeueContinuesAfterUniqueConflict(t *testing.T) {
	now := time.Now()
	blocked := leaseAt(6, "ml-deadhost-diarize", now.Add(-time.Minute))
	next := leaseAt(7, "ml-deadhost-transcribe", now.Add(-time.Minute))
	next.Kind = "transcribe"
	store := &memOrphans{
		unique: []pgtype.UUID{blocked.ID},
		rows: []memLease{
			{row: blocked, status: "processing"},
			{row: next, status: "processing"},
		},
	}
	n, err := requeueOrphanedMLJobsOnStart(context.Background(), store, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || store.rows[0].status != "processing" || store.rows[0].note != db.MLJobLostNote {
		t.Fatalf("conflict row = %+v n=%d", store.rows[0], n)
	}
	if store.rows[1].status != "queued" || store.rows[1].note != db.MLJobRequeuedNote {
		t.Fatalf("later orphan was dropped: %+v", store.rows[1])
	}
}

func TestRequeueOrphanIgnoresMovedLease(t *testing.T) {
	now := time.Now()
	row := leaseAt(8, "ml-deadhost-diarize", now.Add(-time.Minute))
	store := &memOrphans{rows: []memLease{{row: row, status: "processing", moved: true}}}
	n, err := requeueOrphanedMLJobsOnStart(context.Background(), store, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || store.rows[0].status != "processing" || store.rows[0].note != "" {
		t.Fatalf("moved lease was marked: %+v n=%d", store.rows[0], n)
	}
}
