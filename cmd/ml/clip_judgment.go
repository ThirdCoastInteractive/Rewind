package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/clipjudge"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

const clipJudgmentPolicyVersion = "clip-rank-v1"

// releaseStaleClipJudgment drops a judgment whose transcript fingerprint moved.
// The check runs before the GPU yield so a stale row is not requeued every few seconds.
func releaseStaleClipJudgment(ctx context.Context, q *db.Queries, job *db.MlJob) error {
	if q == nil || job == nil || job.TranscriptHash == "" {
		return nil
	}
	hash, err := q.GetTranscriptFingerprint(ctx, job.VideoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: transcript fingerprint missing", mlcore.ErrSuperseded)
	}
	if err != nil {
		return err
	}
	if job.TranscriptHash != hash {
		return fmt.Errorf("%w: transcript fingerprint changed", mlcore.ErrSuperseded)
	}
	return nil
}

func handleClipJudgment(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, ollama *mlcore.Ollama) error {
	providerName := strings.ToLower(strings.TrimSpace(runtimecfg.String(ctx, "clip_judgment.provider")))
	if providerName == "" {
		providerName = "ollama"
	}
	if providerName == "off" {
		return nil
	}
	if providerName != "ollama" && providerName != "jev" {
		return fmt.Errorf("unsupported clip judgment provider %q", providerName)
	}

	q := dbc.Queries(ctx)
	video, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		return fmt.Errorf("clip judgment video: %w", err)
	}
	transcriptHash, err := q.GetTranscriptFingerprint(ctx, job.VideoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: transcript fingerprint missing")
		}
		return err
	}
	if job.TranscriptHash != "" && job.TranscriptHash != transcriptHash {
		return mlcore.ErrSuperseded
	}
	timeline, err := LoadAnalysisTimeline(ctx, q, job.VideoID)
	if err != nil {
		return fmt.Errorf("waiting_assets: analysis timeline: %w", err)
	}
	if timeline == nil || len(timeline.Cues) == 0 {
		return fmt.Errorf("waiting_assets: transcript has no cues")
	}
	zones, err := deadzone.Spans(ctx, q, job.VideoID)
	if err != nil {
		return err
	}
	windows, err := q.ListContextWindowsForVideo(ctx, &db.ListContextWindowsForVideoParams{VideoID: job.VideoID})
	if err != nil {
		return err
	}
	if len(windows) == 0 {
		return nil
	}

	var provider clipjudge.Provider
	modelDigest := ""
	switch providerName {
	case "jev":
		model := strings.TrimSpace(runtimecfg.String(ctx, "clip_judgment.jev_model"))
		if model == "" {
			model = "jev-latest"
		}
		provider = clipjudge.NewJevProvider(model, envOr("TYPESAFE_API_KEY", ""), nil)
		modelDigest = "jev:" + model
	case "ollama":
		model := strings.TrimSpace(runtimecfg.String(ctx, "clip_judgment.model"))
		if model == "" {
			model = runtimecfg.String(ctx, "ml.context_model")
		}
		if model == "" {
			return fmt.Errorf("waiting_model: clip judgment model is not configured")
		}
		selected, digest, release, err := acquireRunnableContextModel(ctx, ollama.ForJob(model), model, nil)
		if err != nil {
			return err
		}
		defer release()
		modelDigest = digest
		local := ollama.ForJob(selected)
		provider = localClipJudge(local, selected, "You are a careful clip editor. Use transcript evidence only and return valid JSON matching the requested schema.")
	}
	job.ModelDigest = modelDigest
	job.PromptVersion = clipjudge.RubricVersion

	events := make([]clipjudge.Event, 0, len(timeline.Events))
	for _, e := range timeline.Events {
		if deadzone.PointInside((e.Start+e.End)/2, zones) {
			continue
		}
		events = append(events, clipjudge.Event{Start: e.Start, End: e.End, Kind: e.Kind, ScorePeak: e.ScorePeak, ScoreMean: e.ScoreMean})
	}
	speech := make([]clipjudge.Interval, 0, len(timeline.Cues))
	for _, cue := range timeline.Cues {
		if deadzone.PointInside(cue.Start, zones) {
			continue
		}
		speech = append(speech, clipjudge.Interval{Start: cue.Start, End: cue.End})
	}

	isCandidate := func(window *db.ListContextWindowsForVideoRow) bool {
		return window != nil && window.ID.Valid && clipjudge.JudgedWindow(window.Kind, window.Origin) && window.EndTs-window.StartTs > 0 && window.EndTs-window.StartTs <= 180
	}
	insideSkip := func(window *db.ListContextWindowsForVideoRow) bool {
		if window == nil || len(zones) == 0 {
			return false
		}
		_, _, ok := deadzone.ClipSpan(window.StartTs, window.EndTs, zones)
		return !ok
	}
	for i, window := range windows {
		if !isCandidate(window) || insideSkip(window) {
			continue
		}
		candidate := clipjudge.Candidate{WindowID: window.ID.String(), Start: window.StartTs, End: window.EndTs}
		var current []string
		speakers := map[string]struct{}{}
		for _, cue := range timeline.Cues {
			if deadzone.PointInside(cue.Start, zones) {
				continue
			}
			line := formatClipCue(cue)
			if cue.End > window.StartTs && cue.Start < window.EndTs {
				current = append(current, line)
				for _, speaker := range cue.Speakers {
					if strings.TrimSpace(speaker) != "" {
						speakers[speaker] = struct{}{}
					}
				}
				if cue.Speaker != "" {
					speakers[cue.Speaker] = struct{}{}
				}
			}
		}
		candidate.Transcript = strings.Join(current, "\n")
		if candidate.Transcript == "" {
			continue
		}
		for speaker := range speakers {
			candidate.Speakers = append(candidate.Speakers, speaker)
		}
		sort.Strings(candidate.Speakers)
		inputHash := clipJudgmentInputHash(timeline.Fingerprint, transcriptHash, candidate)
		if _, err := q.GetCurrentClipJudgment(ctx, &db.GetCurrentClipJudgmentParams{
			WindowID: window.ID, InputHash: inputHash, TimelineHash: timeline.Fingerprint, TranscriptHash: transcriptHash, Provider: provider.Name(),
			ModelDigest: modelDigest, RubricVersion: clipjudge.RubricVersion,
		}); err == nil {
			continue
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		result, err := provider.Evaluate(ctx, candidate)
		if err != nil {
			return err
		}
		features := clipjudge.AudioFeatures(window.StartTs, window.EndTs, events, speech)
		rank, err := clipjudge.Score(result, features)
		if err != nil {
			return err
		}
		judgments, err := json.Marshal(result)
		if err != nil {
			return err
		}
		featureJSON, err := json.Marshal(features)
		if err != nil {
			return err
		}
		if err := saveFencedClipJudgment(ctx, dbc, job, window.ID, inputHash, transcriptHash, video.TranscriptVersion,
			provider.Name(), modelDigest, window.StartTs, window.EndTs, featureJSON, judgments, rank, timeline.Fingerprint, result.Model); err != nil {
			return err
		}
		if err := resetMLJobYields(ctx, q, job); err != nil {
			return err
		}
		if err := resetMLJobTransportFailures(ctx, q, job); err != nil {
			return err
		}
		more := false
		for _, later := range windows[i+1:] {
			if isCandidate(later) && !insideSkip(later) {
				more = true
				break
			}
		}
		if !more {
			continue
		}
		// Saved scores stay. The next short waits while a caption span needs the card.
		yield, yerr := yieldForOpenCard(ctx, q, ollama)
		if yerr != nil {
			return yerr
		}
		if yield {
			if err := bumpMLJobYields(ctx, q, job); err != nil {
				return err
			}
			return openCardYield(yieldBackoff(job.Checkpoint))
		}
		if err := yieldClipJudgmentToPeer(ctx, q, job); err != nil {
			return err
		}
	}
	return nil
}

// Each GPU kind has its own claim loop. A background scorer can win the
// admission race even when a foreground episode is already waiting. Check
// before loading the scorer as well as between completed scores.
func yieldClipJudgmentToPeer(ctx context.Context, q *db.Queries, job *db.MlJob) error {
	kind, id, yield, err := gpuJobShouldYield(ctx, q, "clip_judgment", job.Priority)
	if err != nil || !yield {
		return err
	}
	if err := bumpMLJobYields(ctx, q, job); err != nil {
		return err
	}
	return peerYield(kind, id, yieldBackoff(job.Checkpoint))
}

func localClipJudge(local *mlcore.Ollama, model, system string) *clipjudge.OllamaProvider {
	provider := clipjudge.NewOllamaProvider(model, func(ctx context.Context, prompt string) (string, error) {
		if local == nil {
			return "", fmt.Errorf("waiting_model: Ollama provider is unavailable")
		}
		return local.ChatJSON(ctx, model, system, prompt)
	})
	provider.Repair = func(ctx context.Context, prompt string) (string, error) {
		return local.ChatJSONSchema(ctx, model, system, prompt, clipjudge.OllamaRepairSchema())
	}
	return provider
}

func formatClipCue(c analysistimeline.Cue) string {
	if len(c.Spans) > 0 {
		return analysistimeline.SpeechText(c.Text, c.Spans)
	}
	if c.Speaker != "" {
		return c.Speaker + ": " + c.Text
	}
	if len(c.Speakers) > 0 {
		return "[uncertain] " + c.Text
	}
	return c.Text
}

func saveFencedClipJudgment(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, windowID pgtype.UUID,
	inputHash, transcriptHash string, transcriptVersion int64, provider, modelDigest string, start, end float64,
	features, judgments []byte, rank float64, timelineHash, modelIdentity string) error {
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
	if err = q.LockTranscriptForContext(ctx, job.VideoID); err != nil {
		return err
	}
	if _, err = q.LockContextWindow(ctx, windowID); err != nil {
		return err
	}
	currentHash, err := q.GetTranscriptFingerprint(ctx, job.VideoID)
	if err != nil {
		return err
	}
	currentTimeline, err := LoadAnalysisTimeline(ctx, q, job.VideoID)
	if err != nil {
		return err
	}
	window, err := q.GetContextWindow(ctx, windowID)
	if err != nil {
		return err
	}
	if currentHash != transcriptHash || currentTimeline == nil || currentTimeline.Fingerprint != timelineHash {
		return mlcore.ErrSuperseded
	}
	if window.StartTs != start || window.EndTs != end || window.TranscriptVersion != transcriptVersion {
		return mlcore.ErrSuperseded
	}
	if err := q.MarkClipJudgmentsStaleForWindow(ctx, &db.MarkClipJudgmentsStaleForWindowParams{WindowID: windowID, StartTs: start, EndTs: end}); err != nil {
		return err
	}
	_, err = q.UpsertClipJudgmentCheckpoint(ctx, &db.UpsertClipJudgmentCheckpointParams{
		WindowID: windowID, InputHash: inputHash, EvidenceFingerprint: timelineHash, TranscriptHash: transcriptHash, TranscriptVersion: transcriptVersion,
		Provider: provider, ModelDigest: modelDigest, ModelIdentity: modelIdentity, RubricVersion: clipjudge.RubricVersion, StartTs: start, EndTs: end,
		Features: features, Judgments: judgments, PolicyVersion: clipJudgmentPolicyVersion, Rank: rank, Status: "succeeded", Error: "",
	})
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func clipJudgmentInputHash(timelineHash, transcriptHash string, c clipjudge.Candidate) string {
	raw, _ := json.Marshal(struct {
		Timeline, Transcript string
		Candidate            clipjudge.Candidate
	}{timelineHash, transcriptHash, c})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func clipJudgmentConfiguredIdentity(ctx context.Context) (provider, model string) {
	provider = strings.ToLower(strings.TrimSpace(runtimecfg.String(ctx, "clip_judgment.provider")))
	if provider == "" {
		provider = "ollama"
	}
	switch provider {
	case "jev":
		model = strings.TrimSpace(runtimecfg.String(ctx, "clip_judgment.jev_model"))
		if model == "" {
			model = "jev-latest"
		}
	case "ollama":
		model = strings.TrimSpace(runtimecfg.String(ctx, "clip_judgment.model"))
		if model == "" {
			model = strings.TrimSpace(runtimecfg.String(ctx, "ml.context_model"))
		}
	}
	return provider, model
}

func resolvedClipModelDigest(ctx context.Context, provider, model string) string {
	if provider != "ollama" {
		return model
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	probe := &mlcore.Ollama{BaseURL: envOr("OLLAMA_HOST", "http://127.0.0.1:11434")}
	if digest, err := probe.HasModel(probeCtx, model); err == nil && strings.TrimSpace(digest) != "" {
		return digest
	}
	return model
}

// enqueueClipJudgment queues the current candidate set after its transcript and audio evidence are finalized.
func enqueueClipJudgment(ctx context.Context, q *db.Queries, videoID pgtype.UUID, transcriptHash, timelineHash string) error {
	provider, model := clipJudgmentConfiguredIdentity(ctx)
	if provider == "off" {
		return nil
	}
	if provider != "ollama" && provider != "jev" {
		return fmt.Errorf("unsupported clip judgment provider %q", provider)
	}
	return enqueueClipJudgmentWithModel(ctx, q, videoID, transcriptHash, timelineHash, provider, model, resolvedClipModelDigest(ctx, provider, model))
}

func enqueueClipJudgmentWithModel(ctx context.Context, q *db.Queries, videoID pgtype.UUID, transcriptHash, timelineHash, provider, model, resolvedModel string) error {
	if model == "" {
		return fmt.Errorf("waiting_model: clip judgment model is not configured")
	}
	if strings.TrimSpace(transcriptHash) == "" || strings.TrimSpace(timelineHash) == "" {
		return fmt.Errorf("clip judgment evidence fingerprint is missing")
	}
	if err := q.MarkClipJudgmentsStaleForVideo(ctx, &db.MarkClipJudgmentsStaleForVideoParams{VideoID: videoID, TimelineHash: timelineHash}); err != nil {
		return err
	}
	windows, err := q.ListContextWindowsForVideo(ctx, &db.ListContextWindowsForVideoParams{VideoID: videoID})
	if err != nil {
		return err
	}
	type candidateBound struct {
		ID           string
		Start, End   float64
		Kind, Origin string
	}
	bounds := make([]candidateBound, 0, len(windows))
	for _, w := range windows {
		if w == nil || w.EndTs-w.StartTs <= 0 || w.EndTs-w.StartTs > 180 || !clipjudge.JudgedWindow(w.Kind, w.Origin) {
			continue
		}
		bounds = append(bounds, candidateBound{ID: w.ID.String(), Start: w.StartTs, End: w.EndTs, Kind: w.Kind, Origin: w.Origin})
	}
	boundBytes, _ := json.Marshal(bounds)
	boundSum := sha256.Sum256(boundBytes)
	inputKey := fmt.Sprintf("%s\n%s", timelineHash, hex.EncodeToString(boundSum[:]))
	inputSum := sha256.Sum256([]byte(inputKey))
	modelKey := fmt.Sprintf("%s\n%s\n%s\n%s", provider, model, resolvedModel, clipjudge.RubricVersion)
	modelSum := sha256.Sum256([]byte(modelKey))
	return q.EnqueueClipJudgmentJobs(ctx, &db.EnqueueClipJudgmentJobsParams{
		VideoID: videoID, TranscriptHash: transcriptHash, ModelDigest: hex.EncodeToString(modelSum[:]),
		PromptVersion: clipjudge.RubricVersion, InputHash: hex.EncodeToString(inputSum[:]),
	})
}

var clipJudgmentBackfill = struct {
	sync.Mutex
	afterVideoID pgtype.UUID
}{}

// enqueueClipJudgmentBackfill processes one stable page per maintenance tick.
func enqueueClipJudgmentBackfill(ctx context.Context, dbc *db.DatabaseConnection) error {
	provider, model := clipJudgmentConfiguredIdentity(ctx)
	if provider == "off" {
		return nil
	}
	if provider != "ollama" && provider != "jev" {
		return fmt.Errorf("unsupported clip judgment provider %q", provider)
	}
	resolvedModel := resolvedClipModelDigest(ctx, provider, model)
	q := dbc.Queries(ctx)
	clipJudgmentBackfill.Lock()
	defer clipJudgmentBackfill.Unlock()
	videoIDs, err := q.ListClipJudgmentCandidateVideoIDs(ctx, &db.ListClipJudgmentCandidateVideoIDsParams{AfterVideoID: clipJudgmentBackfill.afterVideoID, PageLimit: 50})
	if err != nil {
		return err
	}
	if len(videoIDs) == 0 {
		clipJudgmentBackfill.afterVideoID = pgtype.UUID{}
		return nil
	}
	for _, videoID := range videoIDs {
		transcriptHash, err := q.GetTranscriptFingerprint(ctx, videoID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return err
		}
		timeline, err := LoadAnalysisTimeline(ctx, q, videoID)
		if err != nil || timeline == nil || timeline.Fingerprint == "" {
			continue
		}
		if err := enqueueClipJudgmentWithModel(ctx, q, videoID, transcriptHash, timeline.Fingerprint, provider, model, resolvedModel); err != nil {
			return err
		}
	}
	last := videoIDs[len(videoIDs)-1]
	clipJudgmentBackfill.afterVideoID = last
	if len(videoIDs) < 50 {
		clipJudgmentBackfill.afterVideoID = pgtype.UUID{}
	}
	return nil
}
