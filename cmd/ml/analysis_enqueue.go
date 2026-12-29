package main

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/internal/voicecampaign"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// enqueueEnrichedContext queues one context job after the transcript, speaker
// turns, and sound events are stored. A later speaker, sound, voice, or visual
// result does not queue another job. A voice-campaign scope does not enqueue.
func enqueueEnrichedContext(ctx context.Context, q *db.Queries, videoID pgtype.UUID) error {
	if voicecampaign.Scoped(ctx) || q == nil || !videoID.Valid {
		return nil
	}
	speakersOn := diarize.Enabled(ctx)
	soundOn := audioevents.Enabled(ctx)
	speakersStored, err := speakerTurnsStored(ctx, q, videoID)
	if err != nil {
		return err
	}
	soundStored, err := soundEventsStored(ctx, q, videoID)
	if err != nil {
		return err
	}
	if !contextEvidenceReady(speakersOn, speakersStored, soundOn, soundStored) {
		return nil
	}
	demand, err := q.HasContextDemand(ctx, videoID)
	if err != nil {
		return err
	}
	if !demand {
		return nil
	}
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (tr == nil || !captions.TranscriptHasSpeech(tr.Text, tr.Cues)) {
		return nil
	}
	if err != nil {
		return err
	}
	video, verr := q.GetVideoByID(ctx, videoID)
	if verr != nil && !errors.Is(verr, pgx.ErrNoRows) {
		return verr
	}
	if video != nil && video.IngestOpen {
		// The recording may retain a duration from an earlier snapshot.
		// Only the ranged scheduler can decide which intervals are ready.
		return nil
	}
	var duration float64
	if verr == nil && video != nil && video.DurationSeconds != nil {
		duration = float64(*video.DurationSeconds)
	}
	if !transcriptReadyForEnrichedContext(duration, tr) {
		return nil
	}
	transcriptHash, err := q.GetTranscriptFingerprint(ctx, videoID)
	if err != nil {
		return err
	}
	if done, err := contextAlreadyFollowed(ctx, q, videoID, transcriptHash); err != nil || done {
		return err
	}
	tl, err := loadAnalysisTimeline(ctx, q, videoID)
	if err != nil {
		return err
	}
	if err := q.MarkClipJudgmentsStaleForVideo(ctx, &db.MarkClipJudgmentsStaleForVideoParams{VideoID: videoID, TimelineHash: tl.Fingerprint}); err != nil {
		return err
	}
	return q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{VideoID: videoID, Kind: plugin.KindContext, Priority: 100, TranscriptHash: transcriptHash, ModelDigest: "", PromptVersion: mlcore.PromptVersion, InputHash: tl.Fingerprint})
}

// contextEvidenceReady is true when every enabled evidence stage has a stored result.
// A stage that is turned off is not a prerequisite.
func contextEvidenceReady(speakersOn, speakersStored, soundOn, soundStored bool) bool {
	if speakersOn && !speakersStored {
		return false
	}
	if soundOn && !soundStored {
		return false
	}
	return true
}

func speakerTurnsStored(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (bool, error) {
	state, err := diarize.LoadLive(ctx, q, videoID)
	if err != nil {
		return false, err
	}
	row, err := q.GetSpeakerTurns(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// At handoff the old DVR turns remain readable while the speaker
	// worker fills archive gaps. Only its final publication replaces
	// the DVR source with the archive fingerprint.
	return row != nil && strings.TrimSpace(row.SourceFingerprint) != "" && row.SourceFingerprint != state.Source, nil
}

func soundEventsStored(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (bool, error) {
	set, err := q.GetLatestAudioEventSet(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return set != nil && set.Status == "succeeded", nil
}

// contextAlreadyFollowed reports a full-file context set or an active job for this transcript.
func contextAlreadyFollowed(ctx context.Context, q *db.Queries, videoID pgtype.UUID, transcriptHash string) (bool, error) {
	sets, err := q.ListContextWindowSetsForVideo(ctx, videoID)
	if err != nil {
		return false, err
	}
	for _, set := range sets {
		if set != nil && set.Status == "succeeded" && set.TranscriptHash == transcriptHash && strings.HasPrefix(set.PromptVersion, mlcore.PromptVersion) {
			return true, nil
		}
	}
	jobs, err := q.ListMLJobsForVideo(ctx, videoID)
	if err != nil {
		return false, err
	}
	for _, job := range jobs {
		if job == nil || job.Kind != plugin.KindContext || !strings.HasPrefix(job.PromptVersion, mlcore.PromptVersion) {
			continue
		}
		if job.TranscriptHash != "" && job.TranscriptHash != transcriptHash {
			continue
		}
		switch job.Status {
		case "queued", "processing", "waiting_model", "waiting_assets", "retry_wait", "paused":
			return true, nil
		}
	}
	return false, nil
}

func transcriptReadyForEnrichedContext(duration float64, tr *db.VideoTranscript) bool {
	return duration > 0 && tr != nil && transcription.TranscriptFinished(duration, tr.Coverage, tr.Cues)
}
