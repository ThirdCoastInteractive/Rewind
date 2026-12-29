package ingest

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/textcls"
	"thirdcoast.systems/rewind/internal/voicematch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// EnqueueOpenedVideo queues whatever this one video is still missing: captions,
// sound events (when enabled), speaker detection (when enabled), and context.
// It does not scan the archive or queue a visual index. Jobs that already match
// the current file stay put.
func EnqueueOpenedVideo(ctx context.Context, q *db.Queries, videoID pgtype.UUID, mediaPath string) {
	if q == nil || !videoID.Valid || runtimecfg.Bool(ctx, "ml.paused") {
		return
	}
	if err := enqueueTranscriptIfMissing(ctx, q, videoID, mediaPath); err != nil {
		slog.Warn("watch enqueue transcript", "video_id", videoID, "error", err)
	}
	if err := audioevents.EnqueueIfMissing(ctx, q, videoID, mediaPath); err != nil {
		slog.Warn("watch enqueue audio events", "video_id", videoID, "error", err)
	}
	if err := diarize.EnqueueIfMissing(ctx, q, videoID, mediaPath); err != nil {
		slog.Warn("watch enqueue diarize", "video_id", videoID, "error", err)
	}
	if err := contextwindow.EnqueueIfMissingQueries(ctx, q, videoID); err != nil {
		slog.Warn("watch enqueue context windows", "video_id", videoID, "error", err)
	}
}

// EnqueueRequestedVideo explicitly resumes only stages this selected video is missing,
// including all enabled prerequisites (captions, sound events, speakers, context,
// speech tone, and voice match when eligible) so downstream stages never stall.
// Ordinary page opens and background maintenance continue to respect cancellation.
func EnqueueRequestedVideo(ctx context.Context, q *db.Queries, videoID pgtype.UUID, mediaPath string) error {
	if q == nil || !videoID.Valid {
		return errors.New("missing video")
	}
	ctx = plugin.WithExplicitEnqueue(ctx)
	if err := q.RequestVideoContextAfterCaptions(ctx, videoID); err != nil {
		return err
	}
	return errors.Join(
		enqueueTranscriptIfMissing(ctx, q, videoID, mediaPath),
		diarize.EnqueueIfMissing(ctx, q, videoID, mediaPath),
		audioevents.EnqueueIfMissing(ctx, q, videoID, mediaPath),
		contextwindow.EnqueueIfMissingQueries(ctx, q, videoID),
		textcls.EnqueueSpeechTone(ctx, q, videoID, false),
		enqueueVoiceMatchIfMissing(ctx, q, videoID),
	)
}

func enqueueVoiceMatchIfMissing(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	if q == nil || !videoID.Valid || !diarize.Enabled(ctx) {
		return nil
	}
	turns, err := q.GetSpeakerTurns(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) || err != nil || turns == nil {
		return nil
	}
	sourceFP := strings.TrimSpace(turns.SourceFingerprint)
	turnHash := strings.TrimSpace(turns.TurnHash)
	if sourceFP == "" || turnHash == "" {
		return nil
	}
	eligible, err := voicematch.HasEligibleProfiles(ctx, q, videoID)
	if err != nil || !eligible {
		return nil
	}
	matches, merr := q.ListValidVoiceAutoMatches(ctx, &db.ListValidVoiceAutoMatchesParams{
		VideoID:           videoID,
		SourceFingerprint: sourceFP,
		TurnHash:          turnHash,
	})
	if merr == nil && len(matches) > 0 {
		return nil
	}
	return plugin.Enqueue(ctx, plugin.Job{
		VideoID:       uuid.UUID(videoID.Bytes).String(),
		Kind:          plugin.KindVoiceMatch,
		Priority:      voicematch.RunnablePriority,
		InputHash:     sourceFP + ":" + turnHash,
		ModelDigest:   voicematch.Model,
		PromptVersion: voicematch.PromptVersion,
	})
}

// enqueueArchivedAnalysis queues speakers and sound events after a real file
// is archived. Each helper no-ops when that result is already stored.
// Context waits until both have finished.
func enqueueArchivedAnalysis(ctx context.Context, q *db.Queries, videoID pgtype.UUID, mediaPath string) {
	if runtimecfg.Bool(ctx, "ml.paused") {
		return
	}
	if err := diarize.EnqueueIfMissing(ctx, q, videoID, mediaPath); err != nil {
		slog.Warn("enqueue diarize", "video_id", videoID, "error", err)
	}
	if err := audioevents.EnqueueIfMissing(ctx, q, videoID, mediaPath); err != nil {
		slog.Warn("enqueue audio events", "video_id", videoID, "error", err)
	}
}
