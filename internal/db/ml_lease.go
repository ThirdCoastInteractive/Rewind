package db

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// MLLeaseTTL matches RecoverStuckMLJobs. A live worker refreshes locked_at
// via HeartbeatMLJob. Older than this, the process that held the lease is gone.
const MLLeaseTTL = 15 * time.Minute

// Notes stamped on a processing row whose worker died. get_ml_job maps them
// to status_text requeued or lost. The requeued note is stored only after
// the row is back on the queue.
const (
	MLJobRequeuedNote = "requeued: worker gone"
	MLJobLostNote     = "lost: worker gone"
)

// MLProcessingLease is one in-flight ml_jobs claim.
type MLProcessingLease struct {
	ID       pgtype.UUID
	VideoID  pgtype.UUID
	Kind     string
	LockedBy string
	LockedAt pgtype.Timestamptz
}

// ListProcessingMLLeases returns every processing claim. The caller decides
// which ones belong to a dead worker.
func (q *Queries) ListProcessingMLLeases(ctx context.Context) ([]MLProcessingLease, error) {
	if q == nil {
		return nil, nil
	}
	rows, err := q.ListProcessingMLLeasesQuery(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]MLProcessingLease, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, MLProcessingLease{
			ID:       row.ID,
			VideoID:  row.VideoID,
			Kind:     row.Kind,
			LockedBy: row.LockedBy,
			LockedAt: row.LockedAt,
		})
	}
	return out, nil
}

// RequeueProcessingMLLease queues one processing row and stamps note.
// It returns false when the lease moved or another active diarize or
// audio_events row already holds that video. Attempts are left alone.
func (q *Queries) RequeueProcessingMLLease(ctx context.Context, row MLProcessingLease, note string) (bool, error) {
	if q == nil {
		return false, nil
	}
	// A sibling active diarize or audio_events row owns the partial unique index.
	// Skipping it keeps one conflict from aborting recovery of every other job.
	n, err := q.RequeueOrphanedMLJob(ctx, &RequeueOrphanedMLJobParams{
		ID:        row.ID,
		LastError: note,
		LockedBy:  row.LockedBy,
		LockedAt:  row.LockedAt,
	})
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// MarkLostMLLease records that a processing claim could not be requeued.
// A lease that heartbeated or finished between the read and this write is left alone.
func (q *Queries) MarkLostMLLease(ctx context.Context, row MLProcessingLease, note string) error {
	if q == nil {
		return nil
	}
	return q.MarkLostMLLeaseQuery(ctx, &MarkLostMLLeaseQueryParams{
		ID:        row.ID,
		LastError: note,
		LockedBy:  row.LockedBy,
		LockedAt:  row.LockedAt,
	})
}
