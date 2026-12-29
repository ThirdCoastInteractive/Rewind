package ingest

import (
	"context"
	"math"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analyzer"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
)

// RecordTranscriptCoverage stores the fraction of the video covered by cues
// and marks that channel's analyzer rollup dirty. Duration is
// videos.duration_seconds. A missing channel_analyzer table does not fail
// caption ingest.
func RecordTranscriptCoverage(ctx context.Context, q *db.Queries, videoID pgtype.UUID, cues []captions.Cue) error {
	if q == nil {
		return nil
	}
	dur, err := q.VideoDurationSeconds(ctx, videoID)
	if err != nil {
		return err
	}
	if err := q.SetVideoTranscriptCoverage(ctx, videoID, analyzer.CueCoverage(cues, dur)); err != nil {
		return err
	}
	return q.MarkChannelAnalyzerDirty(ctx, videoID)
}

// Identical caption content can still have a missing/stale analyzer cache.
// Preserve the transcript and write only when the derived coverage needs repair.
func refreshUnchangedTranscriptCoverage(ctx context.Context, q *db.Queries, videoID pgtype.UUID, cues []captions.Cue) error {
	duration, current, err := q.VideoTranscriptCoverageState(ctx, videoID)
	if err != nil {
		return err
	}
	expected := analyzer.CueCoverage(cues, duration)
	if current.Valid && !math.IsNaN(current.Float64) && !math.IsInf(current.Float64, 0) && current.Float64 >= 0 && current.Float64 <= 1 && math.Abs(current.Float64-expected) <= 1e-6 {
		return nil
	}
	if err := q.SetVideoTranscriptCoverage(ctx, videoID, expected); err != nil {
		return err
	}
	return q.MarkChannelAnalyzerDirty(ctx, videoID)
}
