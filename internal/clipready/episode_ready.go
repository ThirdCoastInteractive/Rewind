package clipready

import (
	"context"
	"encoding/json"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/internal/webhooks"
	"thirdcoast.systems/rewind/pkg/captions"
)

const EventEpisodeReady = "episode.ready"

// MaybeEpisodeReady publishes one episode.ready event after a newly archived
// file is closed and its complete transcript contains valid word timings.
func MaybeEpisodeReady(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	if q == nil || !videoID.Valid {
		return nil
	}
	txq, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	video, err := txq.GetEpisodeReadySource(ctx, videoID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return tx.Commit(ctx)
		}
		return err
	}
	if !episodeSourceReady(video) {
		return tx.Commit(ctx)
	}
	transcript, err := txq.GetVideoTranscript(ctx, videoID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return tx.Commit(ctx)
		}
		return err
	}
	if transcript == nil || !transcription.TranscriptFinished(float64(*video.DurationSeconds), transcript.Coverage, transcript.Cues) ||
		!completeWordTimings(transcript.Cues) {
		return tx.Commit(ctx)
	}
	data, err := json.Marshal(map[string]any{
		"video_id":   uuidText(video.ID),
		"title":      video.Title,
		"channel":    strings.TrimSpace(video.Uploader),
		"duration_s": *video.DurationSeconds,
		"url":        video.Src,
	})
	if err != nil {
		return err
	}
	if err := webhooks.PublishEpisodeReady(ctx, txq, videoID, data); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func episodeSourceReady(video *db.GetEpisodeReadySourceRow) bool {
	return video != nil && video.EpisodeReadyEligibleAt.Valid && !video.IngestOpen &&
		video.DurationSeconds != nil && *video.DurationSeconds > 0 &&
		video.VideoPath != nil && strings.TrimSpace(*video.VideoPath) != ""
}

// RetryPendingEpisodeReady retries a bounded set of eligible episodes whose
// durable event/outbox transaction previously failed.
func RetryPendingEpisodeReady(ctx context.Context, q *db.Queries, limit int32) error {
	if q == nil {
		return nil
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	cursor, err := q.GetEpisodeReadyRetryCursor(ctx)
	if err != nil {
		return err
	}
	ids, err := q.ListPendingEpisodeReadyVideos(ctx, limit)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		if cursor.Valid {
			if err := q.SetEpisodeReadyRetryCursor(ctx, pgtype.UUID{}); err != nil {
				return err
			}
			ids, err = q.ListPendingEpisodeReadyVideos(ctx, limit)
			if err != nil {
				return err
			}
		} else {
			return nil
		}
		if len(ids) == 0 {
			return nil
		}
	}
	var firstErr error
	for _, id := range ids {
		if _, err := q.MarkEpisodeReadyEligible(ctx, id); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := MaybeEpisodeReady(ctx, q, id); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if err := q.SetEpisodeReadyRetryCursor(ctx, ids[len(ids)-1]); err != nil {
		return err
	}
	return firstErr
}

func completeWordTimings(raw []byte) bool {
	var cues []captions.Cue
	if len(raw) == 0 || json.Unmarshal(raw, &cues) != nil || len(cues) == 0 {
		return false
	}
	hasSpeech := false
	for _, cue := range cues {
		if captions.IsSilencePlaceholder(cue.Text) || strings.TrimSpace(cue.Text) == "" {
			continue
		}
		hasSpeech = true
		if len(cue.Words) == 0 {
			return false
		}
		for _, word := range cue.Words {
			if strings.TrimSpace(word.Text) == "" || math.IsNaN(word.Start) || math.IsInf(word.Start, 0) ||
				math.IsNaN(word.End) || math.IsInf(word.End, 0) || word.End <= word.Start ||
				word.Start < cue.Start-.05 || word.End > cue.End+.05 {
				return false
			}
		}
	}
	return hasSpeech
}
