package db

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
)

// StitchLeaseSnapshot is the claim fence for one stitch job.
// ResetStuckStitchJobs requeues a processing row whose updated_at is older
// than 30 minutes. A second worker can claim it while the first ffmpeg is
// still running. Finish and pid writes must match locked_by or they land on
// that new claim.
type StitchLeaseSnapshot struct {
	Status   string
	LockedBy string
}

// StitchLeaseSnapshot reads the status and owner used to detect a stolen claim.
func (q *Queries) StitchLeaseSnapshot(ctx context.Context, id pgtype.UUID) (StitchLeaseSnapshot, error) {
	var snap StitchLeaseSnapshot
	if q == nil || q.db == nil {
		return snap, context.Canceled
	}
	row, err := q.StitchLeaseStitchLeaseSnapshot(ctx, id)
	if err != nil || row == nil {
		return snap, err
	}
	snap.Status = row.Status
	snap.LockedBy = row.LockedBy
	return snap, nil
}

// TouchStitchLease refreshes updated_at only while this worker still owns the
// processing row. False means the claim was reset or taken.
func (q *Queries) TouchStitchLease(ctx context.Context, id pgtype.UUID, lockedBy string) (bool, error) {
	if q == nil || q.db == nil || lockedBy == "" {
		return false, nil
	}
	owner := lockedBy
	n, err := q.StitchLeaseTouchStitchLease(ctx, &StitchLeaseTouchStitchLeaseParams{ID: id, LockedBy: &owner})
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// SetReadyStitchJobLoudness stores a measurement made from the finished export file.
func (q *Queries) SetReadyStitchJobLoudness(ctx context.Context, id pgtype.UUID, lufs float32) error {
	if q == nil || q.db == nil {
		return context.Canceled
	}
	return q.StitchLeaseSetReadyStitchJobLoudness(ctx, &StitchLeaseSetReadyStitchJobLoudnessParams{
		ID:           id,
		LoudnessLufs: &lufs,
	})
}

// SetStitchJobPIDOwned records the ffmpeg pid for the owning worker only.
// The previous owner's exit must not clear the pid of a claim that replaced it.
func (q *Queries) SetStitchJobPIDOwned(ctx context.Context, id pgtype.UUID, lockedBy string, pid *int32) (bool, error) {
	if q == nil || q.db == nil || lockedBy == "" {
		return false, nil
	}
	owner := lockedBy
	n, err := q.StitchLeaseSetStitchJobPIDOwned(ctx, &StitchLeaseSetStitchJobPIDOwnedParams{
		ID:       id,
		LockedBy: &owner,
		Pid:      pid,
	})
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// FinishStitchJobReadyOwned marks the export ready only if this worker still
// owns it. A stale worker finishing after ResetStuck must not complete the
// replacement claim.
func (q *Queries) FinishStitchJobReadyOwned(ctx context.Context, arg *FinishStitchJobReadyParams, lockedBy string) (bool, error) {
	if q == nil || q.db == nil || arg == nil || lockedBy == "" {
		return false, nil
	}
	owner := lockedBy
	n, err := q.StitchLeaseFinishStitchJobReadyOwned(ctx, &StitchLeaseFinishStitchJobReadyOwnedParams{
		ID:              arg.ID,
		FilePath:        arg.FilePath,
		SizeBytes:       arg.SizeBytes,
		DurationSeconds: arg.DurationSeconds,
		LockedBy:        &owner,
	})
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// FinishStitchJobErrorOwned records a failure only for the worker that still
// owns the processing row.
func (q *Queries) FinishStitchJobErrorOwned(ctx context.Context, arg *FinishStitchJobErrorParams, lockedBy string) (bool, error) {
	if q == nil || q.db == nil || arg == nil || lockedBy == "" {
		return false, nil
	}
	owner := lockedBy
	n, err := q.StitchLeaseFinishStitchJobErrorOwned(ctx, &StitchLeaseFinishStitchJobErrorOwnedParams{
		ID:        arg.ID,
		LastError: arg.LastError,
		LockedBy:  &owner,
	})
	if err != nil {
		return false, err
	}
	return n == 1, nil
}
