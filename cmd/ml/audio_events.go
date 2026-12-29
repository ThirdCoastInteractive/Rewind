package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func audioEventsEnabled(ctx context.Context) bool {
	return audioevents.Enabled(ctx)
}

func audioEventsDigest(ctx context.Context) string {
	return audioevents.Digest(ctx)
}

// maybeEnqueueAudioEvents queues media analysis without requiring a transcript.
func maybeEnqueueAudioEvents(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) error {
	if !audioEventsEnabled(ctx) {
		return nil
	}
	if !audioEventsRuntimeReady.Load() {
		return nil
	}
	return enqueueAudioEventsForVideo(ctx, dbc, videoID, audioEventsDigest(ctx))
}

func enqueueAudioEventsForVideo(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, digest string) error {
	video, err := dbc.Queries(ctx).GetVideoByID(ctx, videoID)
	if err != nil {
		return err
	}
	if video.IngestOpen {
		return nil
	}
	path, cleanup := resolveVideoPath(ctx, video, envOr("DOWNLOADS_DIR", "/downloads"))
	if cleanup != nil {
		defer cleanup()
	}
	if path == "" {
		return fmt.Errorf("waiting_assets: no video file")
	}
	return audioevents.EnqueueForFile(ctx, dbc.Queries(ctx), videoID, path, digest)
}

var audioEventsDemandCursor struct {
	sync.Mutex
	id pgtype.UUID
}

// enqueueAudioEventsBackfill queues bounded demand work, or an archive batch when explicitly enabled.
func enqueueAudioEventsBackfill(ctx context.Context, dbc *db.DatabaseConnection) error {
	if runtimecfg.Bool(ctx, "ml.paused") {
		return nil
	}
	if !audioEventsEnabled(ctx) {
		return enqueueSpeakerDependenciesWithoutEvents(ctx, dbc)
	}
	if !audioEventsRuntimeReady.Load() {
		return enqueueSpeakerDependenciesWithoutEvents(ctx, dbc)
	}
	client := audioevents.FromEnv()
	if client.URL == "" {
		return nil
	}
	models, err := client.Models(ctx)
	if err != nil {
		return nil
	}
	digest, ready := audioevents.Ready(models.Models, audioevents.ModelYAMNet)
	if !ready {
		return nil
	}
	q := dbc.Queries(ctx)
	var videos []pgtype.UUID
	backfill := runtimecfg.String(ctx, "audio_events.backfill") == "true" && runtimecfg.Bool(ctx, "ml.catchup")
	if backfill {
		videos, err = q.ListVideosForAudioEventBackfill(ctx, &db.ListVideosForAudioEventBackfillParams{
			ModelDigest: digest, ConfigHash: audioEventsConfigHash(), RowLimit: 50,
		})
	} else {
		audioEventsDemandCursor.Lock()
		defer audioEventsDemandCursor.Unlock()
		videos, err = q.ListVideosForAudioEventDemand(ctx, &db.ListVideosForAudioEventDemandParams{
			AfterVideoID: audioEventsDemandCursor.id, RowLimit: 50,
		})
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if !backfill {
				audioEventsDemandCursor.id = pgtype.UUID{}
			}
			return nil
		}
		return err
	}
	if !backfill {
		if len(videos) == 0 || len(videos) < 50 {
			audioEventsDemandCursor.id = pgtype.UUID{}
		} else {
			audioEventsDemandCursor.id = videos[len(videos)-1]
		}
	}
	for _, videoID := range videos {
		if err := enqueueAudioEventsForVideo(ctx, dbc, videoID, digest); err != nil {
			slog.Warn("enqueue audio events backfill", "video_id", uuid.UUID(videoID.Bytes).String(), "error", err)
		}
		if !backfill {
			if err := maybeEnqueueDiarize(ctx, dbc, videoID); err != nil {
				slog.Warn("enqueue speaker dependency", "video_id", uuidString(videoID), "error", err)
			}
		}
	}
	return nil
}

// enqueueSpeakerDependenciesWithoutEvents keeps explicitly requested speaker work
// moving when the operator has disabled optional sound-event analysis.
func enqueueSpeakerDependenciesWithoutEvents(ctx context.Context, dbc *db.DatabaseConnection) error {
	if runtimecfg.Bool(ctx, "ml.paused") {
		return nil
	}
	if !diarizeEnabled(ctx) {
		return nil
	}
	audioEventsDemandCursor.Lock()
	defer audioEventsDemandCursor.Unlock()
	videos, err := dbc.Queries(ctx).ListVideosForAudioEventDemand(ctx, &db.ListVideosForAudioEventDemandParams{AfterVideoID: audioEventsDemandCursor.id, RowLimit: 50})
	if err != nil {
		return err
	}
	if len(videos) < 50 {
		audioEventsDemandCursor.id = pgtype.UUID{}
	} else {
		audioEventsDemandCursor.id = videos[len(videos)-1]
	}
	for _, id := range videos {
		if err := maybeEnqueueDiarize(ctx, dbc, id); err != nil {
			return err
		}
	}
	return nil
}

// handleAudioEvents extracts local audio, calls YAMNet, and lease-fences atomic publication.
func handleAudioEvents(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, downloadsDir string) error {
	if !audioEventsEnabled(ctx) {
		return fmt.Errorf("%w: audio analysis is disabled", mlcore.ErrWaitingModel)
	}
	if !audioEventsRuntimeReady.Load() {
		return fmt.Errorf("%w: audio events runtime is not ready", mlcore.ErrWaitingModel)
	}
	c := audioevents.FromEnv()
	if c.URL == "" {
		return fmt.Errorf("%w: AUDIO_EVENTS_URL is not configured", mlcore.ErrWaitingModel)
	}
	q := dbc.Queries(ctx)
	video, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: video not found")
		}
		return err
	}
	if video.IngestOpen {
		return fmt.Errorf("%w: waiting for final audio", mlcore.ErrSuperseded)
	}
	videoPath, cleanup := resolveVideoPath(ctx, video, downloadsDir)
	if cleanup != nil {
		defer cleanup()
	}
	if videoPath == "" {
		return fmt.Errorf("waiting_assets: no video file")
	}
	sourceFingerprint, err := audioevents.FingerprintFile(videoPath)
	if err != nil {
		return fmt.Errorf("media source fingerprint: %w", err)
	}
	if job.InputHash != "" && job.InputHash != sourceFingerprint {
		return mlcore.ErrSuperseded
	}
	models, err := c.Models(ctx)
	if err != nil {
		return fmt.Errorf("%w: %v", mlcore.ErrWaitingModel, err)
	}
	modelDigest, ok := audioevents.Ready(models.Models, audioevents.ModelYAMNet)
	if !ok {
		return fmt.Errorf("%w: YAMNet is not installed", mlcore.ErrWaitingModel)
	}
	if job.ModelDigest != "" && job.ModelDigest != audioevents.ModelYAMNet && job.ModelDigest != modelDigest {
		return mlcore.ErrSuperseded
	}
	zones, err := deadzone.Spans(ctx, q, job.VideoID)
	if err != nil {
		return err
	}
	var regions []audioevents.Region
	if len(zones) > 0 {
		regions = make([]audioevents.Region, len(zones))
		for i, zone := range zones {
			regions[i] = audioevents.Region{Start: zone.Start, End: zone.End}
		}
	}
	wavPath, err := cachedFullWav16k(ctx, videoPath)
	result := audioevents.Result{Events: []audioevents.Event{}, Fingerprint: modelDigest, SourceFingerprint: sourceFingerprint, Coverage: audioevents.Coverage{Start: 0, End: 0}}
	if err != nil {
		if !errors.Is(err, errNoAudio) {
			return err
		}
		if video.DurationSeconds != nil && *video.DurationSeconds > 0 {
			result.Coverage.End = float64(*video.DurationSeconds)
		} else {
			return fmt.Errorf("no audio stream and no known video duration")
		}
	} else {
		inferCtx, cancel := context.WithTimeout(ctx, 90*time.Minute)
		result, err = c.AnalyzeSkipping(inferCtx, wavPath, audioevents.ModelYAMNet, sourceFingerprint, audioevents.ConfigVersion, regions)
		cancel()
		if err != nil {
			if strings.Contains(err.Error(), "waiting_model") {
				return fmt.Errorf("%w: %v", mlcore.ErrWaitingModel, err)
			}
			return err
		}
		result.Events = eventsOutside(result.Events, zones)
	}
	if err = audioevents.Validate(result); err != nil {
		return err
	}
	currentFingerprint, err := audioevents.FingerprintFile(videoPath)
	if err != nil || currentFingerprint != sourceFingerprint {
		return mlcore.ErrSuperseded
	}

	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
		return leaseLost(err)
	}
	if _, err = q.LockVideoForContext(ctx, job.VideoID); err != nil {
		return err
	}
	video, err = q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		return err
	}
	currentPath, currentCleanup := resolveVideoPath(ctx, video, downloadsDir)
	if currentCleanup != nil {
		defer currentCleanup()
	}
	if currentPath == "" {
		return fmt.Errorf("waiting_assets: no video file")
	}
	currentFingerprint, err = audioevents.FingerprintFile(currentPath)
	if err != nil || currentFingerprint != sourceFingerprint {
		return mlcore.ErrSuperseded
	}
	coverage, err := json.Marshal(result.Coverage)
	if err != nil {
		return err
	}
	setID, err := q.UpsertAudioEventSet(ctx, &db.UpsertAudioEventSetParams{
		VideoID: job.VideoID, SourceFingerprint: sourceFingerprint, ModelDigest: result.Fingerprint,
		ConfigHash: audioEventsConfigHash(), Status: "succeeded", Coverage: coverage, ConfigVersion: audioevents.ConfigVersion,
	})
	if err != nil {
		return err
	}
	if err = q.DeleteMediaEventsForSet(ctx, setID); err != nil {
		return err
	}
	for ordinal, event := range result.Events {
		if err = q.InsertMediaEvent(ctx, &db.InsertMediaEventParams{
			SetID: setID, Ordinal: int32(ordinal), Kind: event.Kind, StartTs: event.Start, EndTs: event.End,
			ScorePeak: event.ScorePeak, ScoreMean: event.ScoreMean,
		}); err != nil {
			return err
		}
	}
	if err = enqueueEnrichedContext(ctx, q, job.VideoID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func audioEventsConfigHash() string {
	return audioevents.ConfigHash()
}

func eventsOutside(events []audioevents.Event, zones []deadzone.Span) []audioevents.Event {
	if len(zones) == 0 || len(events) == 0 {
		return events
	}
	out := make([]audioevents.Event, 0, len(events))
	for _, event := range events {
		start, end, ok := deadzone.ClipSpan(event.Start, event.End, zones)
		if !ok {
			continue
		}
		event.Start, event.End = start, end
		out = append(out, event)
	}
	return out
}
