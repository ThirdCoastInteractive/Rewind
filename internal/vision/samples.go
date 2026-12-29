package vision

import (
	"context"
	"math"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
)

// planSampleBatch chooses the next uniform samples and the indexes that fall
// outside manual skip ranges. done means the grid is exhausted.
func planSampleBatch(start, end, interval float64, next, max int, zones []deadzone.Span) (base int, times []float64, kept []int, done bool) {
	if interval < 1 || !(end > start) || max < 1 {
		return next, nil, nil, true
	}
	total := int(math.Ceil((end - start) / interval))
	if next < 0 {
		next = 0
	}
	if next >= total {
		return next, nil, nil, true
	}
	base = deadzone.NextGridOutside(start, end, interval, next, zones)
	if base >= total {
		return base, nil, nil, true
	}
	times = sampleTimes(start, end, interval, base, max)
	if len(times) == 0 {
		return base, nil, nil, true
	}
	kept = deadzone.IndexesOutside(times, zones)
	return base, times, kept, false
}

func contiguousIndexRuns(indexes []int) [][]int {
	var runs [][]int
	for _, idx := range indexes {
		if len(runs) == 0 || idx != runs[len(runs)-1][len(runs[len(runs)-1])-1]+1 {
			runs = append(runs, []int{idx})
			continue
		}
		runs[len(runs)-1] = append(runs[len(runs)-1], idx)
	}
	return runs
}

func gridSkipped(zones []deadzone.Span, base, total, next int) bool {
	return len(zones) > 0 && base >= total && next < total
}

func publishFaceProgress(ctx context.Context, q *db.Queries, setID pgtype.UUID, next int32, status string) error {
	if err := q.RestoreNamedFaceAssignments(ctx, setID); err != nil {
		return err
	}
	if err := q.RestoreFaceCorrections(ctx, setID); err != nil {
		return err
	}
	if status == "succeeded" {
		if err := q.RetireFaceIndexes(ctx, setID); err != nil {
			return err
		}
	}
	return q.AdvanceFaceIndex(ctx, &db.AdvanceFaceIndexParams{ID: setID, NextSample: next, Status: status})
}

func advanceVisualSet(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, setID pgtype.UUID, next int32, status, assetError string) error {
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
		return err
	}
	if status == "succeeded" {
		if err = q.RetireVisualIndexes(ctx, setID); err != nil {
			return err
		}
	}
	if err = q.AdvanceVisualIndex(ctx, &db.AdvanceVisualIndexParams{ID: setID, NextSample: next, Status: status, Error: assetError}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
