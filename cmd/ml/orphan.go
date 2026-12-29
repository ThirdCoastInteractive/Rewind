package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// mlOrphanStore is the processing-lease recovery *db.Queries implements.
type mlOrphanStore interface {
	ListProcessingMLLeases(context.Context) ([]db.MLProcessingLease, error)
	RequeueProcessingMLLease(context.Context, db.MLProcessingLease, string) (bool, error)
	MarkLostMLLease(context.Context, db.MLProcessingLease, string) error
}

// requeueOrphanedMLJobsOnStart runs before this process claims anything.
// Every processing row was locked by a process that is no longer alive,
// even when locked_at is still inside the heartbeat window.
func requeueOrphanedMLJobsOnStart(ctx context.Context, store mlOrphanStore, now time.Time) (int, error) {
	return requeueOrphanedMLJobs(ctx, store, now, true)
}

// requeueOrphanedMLJobs returns processing rows to the queue.
// deadWorkers is set only at process start: locked_by belongs to a dead
// process, so a fresh lease is still orphaned. Later passes requeue only a
// stale lease (missing locked_at, or older than db.MLLeaseTTL).
// A diarize or audio_events row blocked by another active job stays
// processing and is marked lost instead of failing the rest of the batch.
func requeueOrphanedMLJobs(ctx context.Context, store mlOrphanStore, now time.Time, deadWorkers bool) (int, error) {
	if store == nil {
		return 0, nil
	}
	rows, err := store.ListProcessingMLLeases(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, row := range rows {
		if !mlProcessingOrphan(row, now, deadWorkers) {
			continue
		}
		ok, err := store.RequeueProcessingMLLease(ctx, row, db.MLJobRequeuedNote)
		if err != nil {
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
				return n, err
			}
			ok = false
		}
		if ok {
			n++
			continue
		}
		if err := store.MarkLostMLLease(ctx, row, db.MLJobLostNote); err != nil {
			return n, err
		}
	}
	return n, nil
}

func mlProcessingOrphan(row db.MLProcessingLease, now time.Time, deadWorkers bool) bool {
	if mlLeaseStale(row.LockedAt, now) || strings.TrimSpace(row.LockedBy) == "" {
		return true
	}
	// At start every remaining locked_by belongs to the previous process.
	return deadWorkers
}

func mlLeaseStale(lockedAt pgtype.Timestamptz, now time.Time) bool {
	if !lockedAt.Valid || lockedAt.Time.IsZero() {
		return true
	}
	return now.Sub(lockedAt.Time) >= db.MLLeaseTTL
}

func logRequeuedMLJobs(n int, err error, where string) {
	if err != nil {
		slog.Error(where, "error", err)
		return
	}
	if n > 0 {
		slog.Info(where, "requeued", n)
	}
}
