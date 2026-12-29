package textcls

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// RunnablePriority places explicit speech-tone requests ahead of background sweeps.
const RunnablePriority = 100

// EnqueueCommentClassifyJob does not queue comment classification.
func EnqueueCommentClassifyJob(context.Context, pgtype.UUID, string, string) error {
	return nil
}

// EnqueueSpeechTone queues speech sentiment and toxicity scoring for one video's
// finished transcript. When force is false it no-ops if the transcript is missing
// or scores already exist.
func EnqueueSpeechTone(ctx context.Context, q *db.Queries, videoID pgtype.UUID, force bool) error {
	if q == nil || !videoID.Valid {
		if force {
			return errors.New("missing video")
		}
		return nil
	}
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		if force {
			return errors.New("generate captions first: this video has no transcript")
		}
		return nil
	}
	if err != nil {
		return err
	}
	if tr == nil || !captions.TranscriptHasSpeech(tr.Text, tr.Cues) {
		if force {
			return errors.New("generate captions first: this video's transcript is empty")
		}
		return nil
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var dur float64
	if video != nil && video.DurationSeconds != nil {
		dur = float64(*video.DurationSeconds)
	}
	if dur > 0 && !transcription.TranscriptFinished(dur, tr.Coverage, tr.Cues) {
		if force {
			return errors.New("transcript is still being written")
		}
		return nil
	}
	if !force {
		scores, serr := q.ListSpeechScoresForVideo(ctx, videoID)
		if serr == nil && len(scores) > 0 {
			return nil
		}
	}
	hash, err := q.GetTranscriptFingerprint(ctx, videoID)
	if err != nil {
		return fmt.Errorf("transcript fingerprint: %w", err)
	}
	sentiment := runtimecfg.String(ctx, "textcls.sentiment_model")
	toxicity := runtimecfg.String(ctx, "textcls.toxicity_model")
	var models []Model
	if c := FromEnv(); c != nil && c.URL != "" {
		if resp, merr := c.Models(ctx); merr == nil {
			models = resp.Models
		}
	}
	digest := DigestForSettings(sentiment, toxicity, models)
	job := plugin.Job{
		VideoID:        uuid.UUID(videoID.Bytes).String(),
		Kind:           plugin.KindSpeechTone,
		Priority:       RunnablePriority,
		TranscriptHash: hash,
		ModelDigest:    digest,
		PromptVersion:  PromptVersion,
	}
	if force {
		return plugin.Requeue(ctx, job)
	}
	return plugin.Enqueue(ctx, job)
}
