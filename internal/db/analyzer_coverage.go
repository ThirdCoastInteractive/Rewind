package db

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// isUndefinedTable reports Postgres SQLSTATE 42P01 (undefined_table).
func isUndefinedTable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P01"
}

// VideoDurationSeconds loads videos.duration_seconds. Missing or non-positive
// durations return 0.
func (q *Queries) VideoDurationSeconds(ctx context.Context, videoID pgtype.UUID) (int, error) {
	if q == nil || q.db == nil || !videoID.Valid {
		return 0, nil
	}
	dur, err := q.VideoDurationSecondsQuery(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if dur == nil || *dur <= 0 {
		return 0, nil
	}
	return int(*dur), nil
}

// SetVideoTranscriptCoverage stores the fraction of the video covered by its cues.
func (q *Queries) SetVideoTranscriptCoverage(ctx context.Context, videoID pgtype.UUID, coverage float64) error {
	if q == nil || q.db == nil || !videoID.Valid {
		return nil
	}
	return q.SetVideoTranscriptCoverageQuery(ctx, &SetVideoTranscriptCoverageQueryParams{
		ID:                 videoID,
		TranscriptCoverage: float32(coverage),
	})
}

// MarkChannelAnalyzerDirty flags the video's channel rollup. A missing
// channel_analyzer table (42P01) is logged and ignored so caption ingest still
// succeeds. Inside a transaction the update runs in a savepoint so the error
// does not abort the caller.
func (q *Queries) MarkChannelAnalyzerDirty(ctx context.Context, videoID pgtype.UUID) error {
	if q == nil || q.db == nil || !videoID.Valid {
		return nil
	}
	err := q.execInSavepoint(ctx, func(inner *Queries) error {
		return inner.MarkChannelAnalyzerDirtyQuery(ctx, videoID)
	})
	if isUndefinedTable(err) {
		slog.Warn("channel_analyzer missing; transcript coverage kept", "error", err)
		return nil
	}
	return err
}

func (q *Queries) execInSavepoint(ctx context.Context, fn func(*Queries) error) error {
	if parent, ok := q.db.(pgx.Tx); ok {
		nested, err := parent.Begin(ctx)
		if err != nil {
			return err
		}
		if err = fn(&Queries{db: nested}); err != nil {
			_ = nested.Rollback(ctx)
			return err
		}
		if err = nested.Commit(ctx); err != nil {
			_ = nested.Rollback(ctx)
			return err
		}
		return nil
	}
	return fn(q)
}

// VideoTranscriptCoverageState reads only the inputs needed to validate the
// cached cue coverage; it does not load transcript or comment bodies.
func (q *Queries) VideoTranscriptCoverageState(ctx context.Context, videoID pgtype.UUID) (int, pgtype.Float8, error) {
	row, err := q.AnalyzerCoverageVideoTranscriptCoverageState(ctx, videoID)
	if err != nil || row == nil {
		return 0, pgtype.Float8{}, err
	}
	duration := 0
	if row.DurationSeconds != nil {
		duration = int(*row.DurationSeconds)
	}
	var coverage pgtype.Float8
	if scanErr := coverage.Scan(float64(row.TranscriptCoverage)); scanErr != nil {
		return duration, pgtype.Float8{}, scanErr
	}
	return duration, coverage, nil
}
