package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/voicecampaign"
	"thirdcoast.systems/rewind/internal/voicematch"
)

func reconcileVoiceSampling(ctx context.Context, q *db.Queries) {
	if n, err := q.RefreshVoiceReferences(ctx, &db.RefreshVoiceReferencesParams{
		PromptVersion: voicematch.ReferenceVersion, ModelDigest: voicematch.Model, Priority: voicematch.Priority,
	}); err != nil {
		slog.Warn("refresh voice references", "error", err)
	} else if n > 0 {
		slog.Info("queued reference-only voice refresh", "videos", n)
		return
	}
	n, err := q.ReconcileVoiceSampling(ctx, &db.ReconcileVoiceSamplingParams{
		QueueLimit: 4, PromptVersion: voicematch.PromptVersion, ModelDigest: voicematch.Model, Priority: voicematch.Priority,
	})
	if err != nil {
		slog.Warn("reconcile voice sampling", "error", err)
	} else if n > 0 {
		slog.Info("queued voice matches with improved sampling", "videos", n)
	}
}

func queueVoiceMatch(ctx context.Context, q *db.Queries, videoID pgtype.UUID, sourceFP, turnHash string) error {
	if voicecampaign.Scoped(ctx) {
		return nil
	}
	eligible, err := voicematch.HasEligibleProfiles(ctx, q, videoID)
	if err != nil || !eligible {
		return err
	}
	params := &db.EnqueueMLJobParams{VideoID: videoID, Kind: "voice_match", Priority: voicematch.Priority, InputHash: sourceFP + ":" + turnHash, ModelDigest: voicematch.Model, PromptVersion: voicematch.PromptVersion}
	if err := q.EnqueueMLJob(ctx, params); err != nil {
		return err
	}
	jobs, err := q.ListMLJobsForVideo(ctx, videoID)
	if err != nil {
		return err
	}
	if !voiceMatchSucceeded(jobs, params.Kind, params.TranscriptHash, params.ModelDigest, params.PromptVersion, params.InputHash) {
		if err = q.RequeueMLJob(ctx, &db.RequeueMLJobParams{VideoID: videoID, Kind: params.Kind, TranscriptHash: params.TranscriptHash, ModelDigest: params.ModelDigest, PromptVersion: params.PromptVersion, InputHash: params.InputHash}); err != nil {
			return err
		}
	}
	return promoteOpenFollowOns(ctx, q, videoID)
}

// voiceMatchSucceeded reports whether this source and turn hash already has a
// succeeded voice match. A failed or missing row still needs a requeue.
func voiceMatchSucceeded(jobs []*db.MlJob, kind, transcriptHash, model, prompt, input string) bool {
	for _, job := range jobs {
		if job == nil {
			continue
		}
		if job.Kind == kind && job.TranscriptHash == transcriptHash && job.ModelDigest == model && job.PromptVersion == prompt && job.InputHash == input && job.Status == "succeeded" {
			return true
		}
	}
	return false
}

// Automatic archive catch-up may be promoted to 40. Reserve the
// foreground separation lane for work ahead of that queue.
const foregroundVoicePriority = 40

func handleVoiceMatch(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, downloadsDir string) error {
	q := dbc.Queries(ctx)
	eligible, err := voicematch.HasEligibleProfiles(ctx, q, job.VideoID)
	if err != nil || !eligible {
		return err
	}
	video, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: video not found")
		}
		return err
	}
	videoPath, cleanup := resolveVideoPath(ctx, video, downloadsDir)
	if cleanup != nil {
		defer cleanup()
	}
	if videoPath == "" {
		return fmt.Errorf("waiting_assets: no video file")
	}
	sourceFP, err := audioevents.FingerprintFile(videoPath)
	if err != nil {
		return fmt.Errorf("waiting_assets: fingerprint video: %w", err)
	}
	turnRow, err := q.GetSpeakerTurns(ctx, job.VideoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: speaker turns are not available")
		}
		return err
	}
	turns, turnHash, err := validatedStoredTurns(turnRow.Turns)
	if err != nil {
		return err
	}
	if turnRow.SourceFingerprint != sourceFP || turnRow.TurnHash != turnHash || job.InputHash != sourceFP+":"+turnHash {
		return mlcore.ErrSuperseded
	}
	if err = ensureVoiceSidecar(ctx); err != nil {
		return err
	}
	c := diarize.FromEnv()
	model, err := c.VoiceModel(ctx)
	if err != nil || !model.Ready || model.Fingerprint == "" {
		return fmt.Errorf("%w: resemblyzer is not ready", mlcore.ErrWaitingModel)
	}
	zones, err := deadzone.Spans(ctx, q, job.VideoID)
	if err != nil {
		return err
	}
	clippedTurns := clipVoiceTurns(turns, zones)
	if len(clippedTurns) == 0 {
		return publishVoiceEmbeddings(ctx, dbc, job, downloadsDir, sourceFP, turnHash, model.Fingerprint, nil)
	}
	wavPath, err := cachedFullWav16k(ctx, videoPath)
	if err != nil {
		if errors.Is(err, errNoAudio) {
			return publishVoiceEmbeddings(ctx, dbc, job, downloadsDir, sourceFP, turnHash, model.Fingerprint, nil)
		}
		return err
	}
	if isRegionPass(job.PromptVersion) {
		refs, err := voicematch.RegionGallery(ctx, q, job.VideoID, model.Fingerprint)
		if err != nil || len(refs) == 0 {
			return err
		}
		var result regionResult
		if err = c.VoiceRegions(ctx, wavPath, clippedTurns, refs, &result, job.Priority < foregroundVoicePriority); err != nil {
			return err
		}
		if result.Fingerprint != model.Fingerprint {
			return mlcore.ErrSuperseded
		}
		if result.Separation == "unavailable" {
			return fmt.Errorf("%w: overlap models unavailable", mlcore.ErrWaitingModel)
		}
		if result.Counts == nil || result.Counts["examined"] != result.Counts["eligible"] || result.Counts["triple_examined"]+result.Counts["triple_unavailable"] != result.Counts["triple_eligible"] {
			return fmt.Errorf("incomplete overlap pass")
		}
		result.references = refs
		slog.Info("resolved time-local voices", "video_id", job.VideoID.String(), "regions", len(result.Regions), "separation", result.Separation)
		return publishVoiceEmbeddings(ctx, dbc, job, downloadsDir, sourceFP, turnHash, model.Fingerprint, nil, &result)
	}
	if job.PromptVersion == voicematch.ReferenceVersion {
		targets, err := q.ListVoiceEnrollmentTargets(ctx, &db.ListVoiceEnrollmentTargetsParams{VideoID: job.VideoID, SourceFingerprint: sourceFP, TurnHash: turnHash})
		if err != nil {
			return err
		}
		needed := map[string]bool{}
		for _, t := range targets {
			if t.SampleEndSeconds == nil {
				needed[t.Speaker] = true
			}
		}
		// Mask rather than remove other voices, so overlap remains excluded.
		clippedTurns = append([]diarize.Turn(nil), clippedTurns...)
		for i, t := range clippedTurns {
			if !needed[t.Speaker] {
				clippedTurns[i].Pooled = true
			}
		}
	}
	response, err := c.VoiceEmbeddings(ctx, wavPath, "cpu", clippedTurns)
	if err != nil {
		if containsWaitingModel(err) {
			return fmt.Errorf("%w: %v", mlcore.ErrWaitingModel, err)
		}
		return err
	}
	if response.Fingerprint != model.Fingerprint {
		return mlcore.ErrSuperseded
	}
	baseEmbeddings := make([]voicematch.Embedding, 0, len(response.Embeddings))
	for _, embedding := range response.Embeddings {
		baseEmbeddings = append(baseEmbeddings, voicematch.Embedding{Speaker: embedding.Speaker, Vector: embedding.Vector, Checks: embedding.Checks, SampleCount: embedding.SampleCount, SpeechSeconds: embedding.SpeechSeconds})
	}
	targets, err := q.ListVoiceEnrollmentTargets(ctx, &db.ListVoiceEnrollmentTargetsParams{VideoID: job.VideoID, SourceFingerprint: sourceFP, TurnHash: turnHash})
	if err != nil {
		return err
	}
	for _, target := range targets {
		if target.SampleEndSeconds == nil || len(target.SampleSpans) == 0 {
			continue
		}
		var selected []voicematch.SpeakerReelSnippet
		if err = json.Unmarshal(target.SampleSpans, &selected); err != nil {
			return fmt.Errorf("decode enrollment sample spans: %w", err)
		}
		clipped := clipVoiceTurns(voiceTurnsForReference(turns, target.Speaker, selected), zones)
		if len(clipped) == 0 {
			continue
		}
		ranged, rangeErr := c.VoiceReferenceEmbeddings(ctx, wavPath, "cpu", clipped)
		if rangeErr != nil {
			if containsWaitingModel(rangeErr) {
				return fmt.Errorf("%w: %v", mlcore.ErrWaitingModel, rangeErr)
			}
			return rangeErr
		}
		if ranged.Fingerprint != model.Fingerprint {
			return mlcore.ErrSuperseded
		}
		for _, embedding := range ranged.Embeddings {
			if embedding.Speaker == target.Speaker {
				baseEmbeddings = append(baseEmbeddings, voicematch.Embedding{Speaker: embedding.Speaker, ReferenceID: target.ReferenceID, Vector: embedding.Vector, SampleCount: embedding.SampleCount, SpeechSeconds: embedding.SpeechSeconds})
			}
		}
	}
	return publishVoiceEmbeddings(ctx, dbc, job, downloadsDir, sourceFP, turnHash, response.Fingerprint, baseEmbeddings)
}

func clipVoiceTurns(turns []diarize.Turn, zones []deadzone.Span) []diarize.Turn {
	if len(zones) == 0 {
		return turns
	}
	out := make([]diarize.Turn, 0, len(turns))
	for _, turn := range turns {
		start, end, ok := deadzone.ClipSpan(turn.Start, turn.End, zones)
		if !ok {
			continue
		}
		turn.Start, turn.End = start, end
		out = append(out, turn)
	}
	return out
}

func voiceTurnsForReference(turns []diarize.Turn, speaker string, spans []voicematch.SpeakerReelSnippet) []diarize.Turn {
	clipped := make([]diarize.Turn, 0, len(spans))
	for _, span := range spans {
		start := len(clipped)
		hasSpeaker := false
		for _, turn := range turns {
			if turn.End <= span.Start || turn.Start >= span.End {
				continue
			}
			a, b := turn.Start, turn.End
			if a < span.Start {
				a = span.Start
			}
			if b > span.End {
				b = span.End
			}
			if b > a {
				turn.Start, turn.End = a, b
				clipped = append(clipped, turn)
				hasSpeaker = hasSpeaker || turn.Speaker == speaker
			}
		}
		if !hasSpeaker {
			clipped = clipped[:start]
		}
	}
	return clipped
}
func validatedStoredTurns(raw []byte) ([]diarize.Turn, string, error) {
	var turns []diarize.Turn
	if err := json.Unmarshal(raw, &turns); err != nil {
		return nil, "", fmt.Errorf("invalid stored speaker turns: %w", err)
	}
	if err := diarize.ValidateTurns(turns); err != nil {
		return nil, "", err
	}
	encoded, err := json.Marshal(turns)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(encoded)
	return turns, hex.EncodeToString(sum[:]), nil
}

func isRegionPass(version string) bool {
	return version == voicematch.RegionVersion || version == "voice-match-v7-regions" || version == "voice-match-v6-regions" || version == "voice-match-v5-regions" || version == "voice-match-v4-regions"
}

type regionResult struct {
	Counts      map[string]int      `json:"counts"`
	Fingerprint string              `json:"fingerprint"`
	Regions     []voicematch.Region `json:"regions"`
	Separation  string              `json:"separation"`
	references  []voicematch.RegionReference
}

func publishVoiceEmbeddings(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, downloadsDir, sourceFP, turnHash, modelFP string, embeddings []voicematch.Embedding, result ...*regionResult) error {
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
	v, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		return err
	}
	path, cleanup := resolveVideoPath(ctx, v, downloadsDir)
	if cleanup != nil {
		defer cleanup()
	}
	if path == "" {
		return fmt.Errorf("waiting_assets: no video file")
	}
	currentFP, err := audioevents.FingerprintFile(path)
	if err != nil {
		return fmt.Errorf("waiting_assets: video media cannot be fingerprinted: %w", err)
	}
	if currentFP != sourceFP {
		return mlcore.ErrSuperseded
	}
	turnRow, err := q.LockSpeakerIdentityTurns(ctx, job.VideoID)
	if err != nil {
		return err
	}
	_, currentTurnHash, err := validatedStoredTurns(turnRow.Turns)
	if err != nil {
		return err
	}
	if turnRow.SourceFingerprint != sourceFP || currentTurnHash != turnHash || turnRow.TurnHash != turnHash {
		return mlcore.ErrSuperseded
	}

	in := voicematch.PublishInput{
		ReferenceOnly: job.PromptVersion == voicematch.ReferenceVersion,
		JobID:         job.ID, LeaseToken: job.LeaseToken, Checkpoint: job.Checkpoint,
		VideoID: job.VideoID, SourceFingerprint: sourceFP, TurnHash: turnHash, ModelFingerprint: modelFP, Embeddings: embeddings,
	}
	if isRegionPass(job.PromptVersion) {
		if len(result) == 0 {
			return nil
		}
		var turns []analysistimeline.Turn
		if err = json.Unmarshal(turnRow.Turns, &turns); err != nil {
			return err
		}
		raw, err := json.Marshal(map[string]any{"overlap_counts": result[0].Counts})
		if err != nil {
			return err
		}
		n, err := q.UpdateMLJobProgress(ctx, &db.UpdateMLJobProgressParams{ID: job.ID, LeaseToken: job.LeaseToken, Checkpoint: raw})
		if err != nil {
			return err
		}
		if n != 1 {
			return mlcore.ErrSuperseded
		}
		if err = voicematch.PublishRegions(ctx, q, in, turns, result[0].references, result[0].Regions); err != nil {
			return err
		}
	} else {
		if err = voicematch.Process(ctx, q, in); err != nil {
			return err
		}
		if !in.ReferenceOnly && len(embeddings) > 0 {
			priority := int32(voicematch.Priority)
			if job.Priority < foregroundVoicePriority {
				priority = job.Priority
			}
			if err = q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{VideoID: job.VideoID, Kind: "voice_match", Priority: priority, InputHash: job.InputHash, ModelDigest: voicematch.Model, PromptVersion: voicematch.RegionVersion}); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

func containsWaitingModel(err error) bool {
	return err != nil && (errors.Is(err, mlcore.ErrWaitingModel) || strings.Contains(err.Error(), "waiting_model"))
}
