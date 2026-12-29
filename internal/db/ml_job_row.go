package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
)

// PauseMLJob pauses one claimable job and drops its lease. It returns rows affected.
// A processing row keeps its lease. The worker finishes the unit already in a
// model, then pauses instead of taking the next span.
func (q *Queries) PauseMLJob(ctx context.Context, id pgtype.UUID) (int64, error) {
	n, err := q.PauseMLJobQuery(ctx, id)
	if err != nil {
		return 0, err
	}
	marked, err := q.MarkMLJobPause(ctx, id)
	if err != nil {
		return n, err
	}
	return n + marked, nil
}

// ReleaseProcessingMLJobs returns every in-flight row to the queue in one
// statement. Worker start uses RequeueProcessingMLLease instead: one diarize
// unique-index conflict must not abort the rest, and the row records
// MLJobRequeuedNote. This statement does not write that note.
func (q *Queries) ReleaseProcessingMLJobs(ctx context.Context) error {
	if q == nil {
		return nil
	}
	return q.ReleaseProcessingMLJobsQuery(ctx)
}

// ListActiveOpenVideoIDs returns videos that have a claimable or running open job.
func (q *Queries) ListActiveOpenVideoIDs(ctx context.Context) ([]pgtype.UUID, error) {
	if q == nil {
		return nil, nil
	}
	return q.ListActiveOpenVideoIDsQuery(ctx)
}

// MinOpenPriority is the hottest open priority still active for this video.
func (q *Queries) MinOpenPriority(ctx context.Context, videoID pgtype.UUID) (int32, bool, error) {
	if q == nil || !videoID.Valid {
		return 0, false, nil
	}
	raw, err := q.MinOpenPriorityQuery(ctx, videoID)
	if err != nil {
		return 0, false, err
	}
	switch priority := raw.(type) {
	case nil:
		return 0, false, nil
	case int32:
		return priority, true, nil
	case int64:
		return int32(priority), true, nil
	default:
		return 0, false, fmt.Errorf("min open priority: %T", raw)
	}
}

// OpenCardNeeded is true when an open caption span or a speaker model is waiting
// for the card. Context stays off the card until that work is claimed.
func (q *Queries) OpenCardNeeded(ctx context.Context) (bool, error) {
	if q == nil {
		return false, nil
	}
	return q.OpenCardNeededQuery(ctx)
}

// ReleaseOpenCardWaits lets a VRAM wait claim again once the card can hold it.
func (q *Queries) ReleaseOpenCardWaits(ctx context.Context) error {
	if q == nil {
		return nil
	}
	if err := q.ReleaseOpenCardWaitsQuery(ctx); err != nil {
		return err
	}
	return q.ReleaseOpenCardHealth(ctx)
}

// ListOpenVideoJobs returns one row per kind for videos with active open work.
// A running row wins over an older finished row of the same kind.
func (q *Queries) ListOpenVideoJobs(ctx context.Context) ([]*ListRecentMLJobsRow, error) {
	if q == nil {
		return nil, nil
	}
	rows, err := q.ListOpenVideoJobsQuery(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]*ListRecentMLJobsRow, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		item := new(ListRecentMLJobsRow)
		*item = ListRecentMLJobsRow(*row)
		items = append(items, item)
	}
	return items, nil
}

// ListParkedMLJobCounts returns active runtime-owned parked jobs grouped by runtime.
func (q *Queries) ListParkedMLJobCounts(ctx context.Context) (map[string]int64, error) {
	if q == nil {
		return map[string]int64{}, nil
	}
	rows, err := q.MlJobRowListParkedMLJobCounts(ctx)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		counts[row.ParkedByRuntime] = row.Column2
	}
	return counts, nil
}

// ListMLJobsForPage is the recent queue plus the other jobs on videos that are open.
func (q *Queries) ListMLJobsForPage(ctx context.Context) ([]*ListRecentMLJobsRow, error) {
	recent, err := q.ListRecentMLJobs(ctx)
	if err != nil {
		return nil, err
	}
	extra, err := q.ListOpenVideoJobs(ctx)
	if err != nil {
		return nil, err
	}
	return mergeMLJobPage(recent, extra), nil
}

func mergeMLJobPage(parts ...[]*ListRecentMLJobsRow) []*ListRecentMLJobsRow {
	seen := map[string]bool{}
	out := make([]*ListRecentMLJobsRow, 0)
	for _, part := range parts {
		for _, row := range part {
			if row == nil {
				continue
			}
			key := row.Kind + ":" + row.Status
			if row.ID.Valid {
				key = row.ID.String()
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, row)
		}
	}
	return out
}

// ResumeMLJob queues one paused job and drops its lease. It returns rows affected.
func (q *Queries) ResumeMLJob(ctx context.Context, id pgtype.UUID) (int64, error) {
	return q.ResumeMLJobQuery(ctx, id)
}

// MLJobLeaseActive reports whether this worker still owns a processing job.
// Reading avoids waking every Jobs subscriber once per second.
func (q *Queries) MLJobLeaseActive(ctx context.Context, id, token pgtype.UUID) (bool, error) {
	return q.MlJobRowMLJobLeaseActive(ctx, &MlJobRowMLJobLeaseActiveParams{ID: id, LeaseToken: token})
}

// FinishOwnedMLJob records an outcome only while the caller still owns its lease.
// The affected row count fences completion notifications against racing cancels.
func (q *Queries) FinishOwnedMLJob(ctx context.Context, arg *FinishMLJobParams) (int64, error) {
	tag, err := q.db.Exec(ctx, finishMLJob,
		arg.Status, arg.LastError, arg.ModelDigest, arg.PromptVersion,
		arg.RetrySeconds, arg.ID, arg.LeaseToken,
	)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
