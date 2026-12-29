package contextwindow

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
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// PromptVersion is the context-generation prompt identity shared with the SQL trigger.
const PromptVersion = "context-v6-timeline"

// ValidateForVideo uses the playable recording clock while capture is open.
// A duration left by an earlier playback snapshot is not the live limit.
func ValidateForVideo(start, end float64, title string, video *db.Video) error {
	if !video.IngestOpen {
		return Validate(start, end, title, video.DurationSeconds)
	}
	if video.PlayableThrough == nil || math.IsNaN(*video.PlayableThrough) || math.IsInf(*video.PlayableThrough, 0) || end > *video.PlayableThrough {
		return fmt.Errorf("context window extends beyond the playable recording")
	}
	return Validate(start, end, title, nil)
}

// Validate checks bounds against the video duration and requires a title.
func Validate(start, end float64, title string, durationSeconds *int32) error {
	if math.IsNaN(start) || math.IsNaN(end) || math.IsInf(start, 0) || math.IsInf(end, 0) || start < 0 || end <= start || strings.TrimSpace(title) == "" || (durationSeconds != nil && end > float64(*durationSeconds)) {
		return fmt.Errorf("invalid context window bounds or title")
	}
	return nil
}

// transcriptReady is false when duration is missing or captions are still partial.
func transcriptReady(duration *int32, coverage, cues []byte) bool {
	if duration == nil {
		return false
	}
	return transcription.TranscriptFinished(float64(*duration), coverage, cues)
}

// Enqueue queues context-window generation for the current transcript fingerprint.
func Enqueue(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) error {
	q := dbc.Queries(ctx)
	transcript, err := q.GetVideoTranscript(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("generate captions first: this video has no transcript")
	}
	if err != nil {
		return err
	}
	if !captions.TranscriptHasSpeech(transcript.Text, transcript.Cues) {
		return fmt.Errorf("generate captions first: this video's transcript is empty")
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if video != nil && video.IngestOpen {
		return enqueueOpenPrefix(ctx, q, videoID, video, transcript)
	}
	var duration *int32
	if err == nil && video != nil {
		duration = video.DurationSeconds
	}
	if !transcriptReady(duration, transcript.Coverage, transcript.Cues) {
		return errors.New("transcript is still being written")
	}
	hash, err := q.GetTranscriptFingerprint(ctx, videoID)
	if err != nil {
		return err
	}
	if err = plugin.Requeue(ctx, plugin.Job{
		VideoID: uuid.UUID(videoID.Bytes).String(), Kind: plugin.KindContext, Priority: 100,
		TranscriptHash: hash, PromptVersion: PromptVersion,
	}); err != nil {
		return err
	}
	if err := q.PromoteContextJobs(ctx, &db.PromoteContextJobsParams{VideoID: videoID, TranscriptHash: hash}); err != nil {
		return err
	}
	return q.SupersedeStaleContextJobs(ctx, &db.SupersedeStaleContextJobsParams{VideoID: videoID, TranscriptHash: hash})
}

// EnqueueIfMissing queues context for a video without re-running a succeeded
// generation for the current transcript.
func EnqueueIfMissing(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) error {
	return EnqueueIfMissingQueries(ctx, dbc.Queries(ctx), videoID)
}

// EnqueueIfMissingQueries is EnqueueIfMissing for a caller that already holds Queries.
// A succeeded set stays put. Short coverage is a new job from EnqueueFreshIfShort.
func EnqueueIfMissingQueries(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	if q == nil {
		return nil
	}
	transcript, err := q.GetVideoTranscript(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !captions.TranscriptHasSpeech(transcript.Text, transcript.Cues) {
		return nil
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	if video != nil && video.IngestOpen {
		return enqueueOpenPrefix(ctx, q, videoID, video, transcript)
	}
	var duration *int32
	if video != nil {
		duration = video.DurationSeconds
	}
	if !transcriptReady(duration, transcript.Coverage, transcript.Cues) {
		return nil
	}
	hash, err := q.GetTranscriptFingerprint(ctx, videoID)
	if err != nil {
		return err
	}
	sets, err := q.ListContextWindowSetsForVideo(ctx, videoID)
	if err != nil {
		return err
	}
	for _, set := range sets {
		if set != nil && set.TranscriptHash == hash && set.Status == "succeeded" && fullFilePrompt(set.PromptVersion) {
			return q.SupersedeStaleContextJobs(ctx, &db.SupersedeStaleContextJobsParams{VideoID: videoID, TranscriptHash: hash})
		}
	}
	if err = plugin.Enqueue(ctx, plugin.Job{
		VideoID: uuid.UUID(videoID.Bytes).String(), Kind: plugin.KindContext, Priority: 100,
		TranscriptHash: hash, PromptVersion: PromptVersion,
	}); err != nil {
		return err
	}
	if err := q.PromoteContextJobs(ctx, &db.PromoteContextJobsParams{VideoID: videoID, TranscriptHash: hash}); err != nil {
		return err
	}
	return q.SupersedeStaleContextJobs(ctx, &db.SupersedeStaleContextJobsParams{VideoID: videoID, TranscriptHash: hash})
}

// Job returns the current context-window ML job for a video transcript fingerprint.
func Job(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) (*db.MlJob, error) {
	hash, err := dbc.Queries(ctx).GetTranscriptFingerprint(ctx, videoID)
	if err != nil {
		return nil, err
	}
	return dbc.Queries(ctx).GetMLJobByKey(ctx, &db.GetMLJobByKeyParams{
		VideoID: videoID, Kind: "context_windows", TranscriptHash: hash,
	})
}
