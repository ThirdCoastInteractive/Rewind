package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/plugin"
)

var errTimingReview = errors.New("word timing needs source review")

func alignmentFailure(job *db.MlJob, saved int, cause error) error {
	err := fmt.Errorf("repair word times: %w", cause)
	// A second identical rejection after both acoustic reads is deterministic.
	// Keep partial progress and infrastructure failures on the ordinary budget.
	if saved == 0 && job.FailureCount > 0 && errors.Is(cause, wordalign.ErrUnconfirmedWord) && job.LastError == err.Error() {
		return fmt.Errorf("%w: %w", errTimingReview, err)
	}
	return err
}

func handleAlignWords(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob) error {
	if job == nil {
		return errors.New("alignment job is missing")
	}
	if dbc == nil {
		return errors.New("database unavailable")
	}
	if !job.LeaseToken.Valid {
		return errors.New("alignment worker requires a lease")
	}
	var start, end float64
	if job.RangeStart != nil && job.RangeEnd != nil {
		start, end = *job.RangeStart, *job.RangeEnd
	}
	held, err := dbc.Queries(ctx).HeldExportsForTimingJob(ctx, job.ID)
	if err != nil {
		return err
	}
	options, err := heldCensorOptions(ctx, held)
	if err != nil {
		return err
	}
	for _, opt := range options {
		if saved, err := wordalign.AlignLeasedWordGaps(ctx, dbc, job, start, end, opt); err != nil {
			if errors.Is(err, wordalign.ErrMoreWordGaps) {
				return vision.ErrYield
			}
			return alignmentFailure(job, saved, err)
		}
	}
	return nil
}

func heldCensorOptions(ctx context.Context, held []*db.HeldExportsForTimingJobRow) ([]censor.Options, error) {
	var options []censor.Options
	seen := map[string]bool{}
	for _, row := range held {
		raw := row.CensorOptions
		if seen[raw] {
			continue
		}
		seen[raw] = true
		opt := censor.FromRuntime(ctx)
		if raw != "" {
			opt = censor.Options{}
			if err := json.Unmarshal([]byte(raw), &opt); err != nil {
				return nil, fmt.Errorf("read frozen export censor settings: %w", err)
			}
		}
		options = append(options, opt)
	}
	if len(options) == 0 {
		options = append(options, censor.FromRuntime(ctx))
	}
	return options, nil
}

// A crash between finishing an alignment and waking its exports must not
// leave a queued export waiting on that finished job.
func finishOwnedJobWithDependents(ctx context.Context, q *db.Queries, job *db.MlJob, p *db.FinishMLJobParams) (int64, error) {
	replaceContext := p.Status == "superseded" && canReplaceContext(job)
	if !replaceContext && job.Kind != plugin.KindAlignWords && !transcription.IsExportPassageRepair(job) {
		return q.FinishOwnedMLJob(ctx, p)
	}
	write, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	changed, err := write.FinishOwnedMLJob(ctx, p)
	if err != nil || changed == 0 {
		return changed, err
	}
	if replaceContext {
		if err := queueReplacementContext(ctx, write, job); err != nil {
			return 0, err
		}
		return changed, tx.Commit(ctx)
	}
	switch p.Status {
	case "succeeded", "failed", "cancelled", "superseded":
		if transcription.IsExportPassageRepair(job) {
			err = resolveHeldTimings(ctx, write, job, p.Status)
		} else {
			_, err = write.ResumeStitchExportsForJob(ctx, p.ID)
		}
	}
	if err != nil {
		return 0, err
	}
	return changed, tx.Commit(ctx)
}
