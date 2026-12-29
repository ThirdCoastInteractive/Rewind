package transcription

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// InsertAlignWords queues gap-only repair for a transcript or a bounded source range.
func InsertAlignWords(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, start, end *float64) (string, error) {
	if dbc == nil || dbc.Pool == nil {
		return "", fmt.Errorf("database unavailable")
	}
	job, err := RequestWordTiming(ctx, dbc.Queries(ctx), videoID, start, end, true)
	if err != nil {
		return "", err
	}
	return uuid.UUID(job.ID.Bytes).String(), nil
}

// RequestWordTiming can share a transaction with a waiting export. Only an
// explicit retry revives stopped work for an identical transcript and range.
func RequestWordTiming(ctx context.Context, q *db.Queries, videoID pgtype.UUID, start, end *float64, retryStopped bool) (*db.EnqueueAlignWordsRow, error) {
	if !videoID.Valid {
		return nil, fmt.Errorf("video_id is required")
	}
	input := "gaps"
	if (start == nil) != (end == nil) || (start != nil && (math.IsNaN(*start) || math.IsNaN(*end) || math.IsInf(*start, 0) || math.IsInf(*end, 0) || *start < 0 || *end <= *start)) {
		return nil, fmt.Errorf("invalid alignment range")
	}
	if start != nil {
		input = fmt.Sprintf("range:%.3f:%.3f", *start, *end)
	}
	hash, err := q.GetTranscriptFingerprint(ctx, videoID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(hash) == "" {
		return nil, fmt.Errorf("transcript not found")
	}
	job, err := q.EnqueueAlignWords(ctx, &db.EnqueueAlignWordsParams{
		VideoID: videoID, Priority: 40, TranscriptHash: hash, InputHash: input,
		RangeStart: start, RangeEnd: end, RetryStopped: retryStopped,
	})
	if err != nil {
		return nil, err
	}
	if job == nil || !job.ID.Valid {
		return nil, fmt.Errorf("alignment job was not queued")
	}
	return job, nil
}

// QueueMissingWordTimes schedules a gap check for a finished transcript. Automatic
// intake uses the normal deduplicating queue, which respects stopped jobs.
func QueueMissingWordTimes(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	tr, err := q.GetRepairedVideoTranscript(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && len(tr.Cues) == 0) {
		tr, err = q.GetVideoTranscript(ctx, videoID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	cues, err := censor.LoadRich(tr.Cues)
	if err != nil {
		return err
	}
	if !needsAlignment(cues, censor.FromRuntime(ctx)) {
		return nil
	}
	hash, err := q.GetTranscriptFingerprint(ctx, videoID)
	if err != nil {
		return err
	}
	return q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{VideoID: videoID, Kind: plugin.KindAlignWords, Priority: plugin.PriorityBackground, TranscriptHash: hash, ModelDigest: "whisperx-source-v1", PromptVersion: AlignWordsPrompt, InputHash: "gaps"})
}
