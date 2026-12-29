package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/clipjudge"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/internal/waveform"
	"thirdcoast.systems/rewind/pkg/captions"
)

const contextClipJudgeSystem = "You are a careful clip editor. Use transcript evidence only and return valid JSON matching the requested schema."

// contextBatchOrdinal is the per-chunk (set_id, ordinal) key.
// Parents use chunk*1000+index. Shorts use chunk*1000+500+index so they stay
// in the chunk band and do not use the final pass's 10000+ ordinals.
func contextBatchOrdinal(chunkIndex, index int, short bool) int32 {
	if short {
		return int32(chunkIndex*1000 + 500 + index)
	}
	return int32(chunkIndex*1000 + index)
}

// releaseUnfinishedContext drops a context job that cannot run.
// A partial transcript, or a fingerprint that has moved, must leave the queue
// before the GPU yield. Otherwise that row is claimed and requeued every few
// seconds and stays in front of context work that can actually run.
func releaseUnfinishedContext(ctx context.Context, q *db.Queries, job *db.MlJob) error {
	if q == nil || job == nil {
		return nil
	}
	video, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: video missing", mlcore.ErrSuperseded)
		}
		return err
	}
	if _, live := contextwindow.LiveJob(job); live {
		if video.IngestOpen {
			return nil
		}
		return mlcore.ErrSuperseded
	}
	if video.IngestOpen {
		// Legacy prefix and full-file jobs cannot publish against a moving
		// recording. Submit the next sealed interval using its stable key.
		if err := contextwindow.EnqueuePrefixQueries(ctx, q, job.VideoID); err != nil {
			return err
		}
		return mlcore.ErrSuperseded
	}
	// Queue dependency checks accept any stored speaker turns. A direct
	// archive request can arrive while those still belong to the live DVR.
	// Yield before GPU admission until the final speaker transaction commits.
	if diarize.Enabled(ctx) {
		state, err := diarize.LoadLive(ctx, q, job.VideoID)
		if err != nil {
			return err
		}
		if state.Archive != "" {
			return &yieldNote{text: "waiting for archive speaker coverage", retrySeconds: 30}
		}
	}
	var duration float64
	if video != nil && video.DurationSeconds != nil {
		duration = float64(*video.DurationSeconds)
	}
	tr, err := q.GetVideoTranscript(ctx, job.VideoID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && tr == nil) {
		return fmt.Errorf("%w: transcript missing", mlcore.ErrSuperseded)
	}
	if err != nil {
		return err
	}
	hash, err := q.GetTranscriptFingerprint(ctx, job.VideoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: transcript fingerprint missing", mlcore.ErrSuperseded)
	}
	if err != nil {
		return err
	}
	if job.TranscriptHash != "" && job.TranscriptHash != hash {
		return fmt.Errorf("%w: transcript fingerprint changed", mlcore.ErrSuperseded)
	}
	if strings.HasPrefix(job.PromptVersion, contextwindow.PrefixPromptVersion) {
		if video != nil && contextwindow.PrefixEligible(video.IngestOpen, video.PlayableThrough, tr.Cues) {
			return nil
		}
		return fmt.Errorf("%w: prefix cues are not inside playable_through", mlcore.ErrSuperseded)
	}
	if finished := contextTranscriptFinished(tr, duration); finished != nil {
		return fmt.Errorf("%w: %v", mlcore.ErrSuperseded, finished)
	}
	return nil
}

// contextTranscriptFinished reports whether the transcript covers the video.
// A partial transcript returns an error containing waiting_assets.
func contextTranscriptFinished(tr *db.VideoTranscript, duration float64) error {
	if tr == nil {
		return fmt.Errorf("waiting_assets: transcript missing")
	}
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return fmt.Errorf("waiting_assets: video duration missing")
	}
	if !transcription.TranscriptFinished(duration, tr.Coverage, tr.Cues) {
		return fmt.Errorf("waiting_assets: transcript coverage is partial")
	}
	return nil
}

func contextTranscriptCoverage(raw []byte) ([][2]float64, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, true, nil
	}
	var ranges [][2]float64
	if err := json.Unmarshal(trimmed, &ranges); err != nil {
		return nil, false, fmt.Errorf("transcript coverage: %w", err)
	}
	if len(ranges) == 0 {
		return nil, true, nil
	}
	return ranges, false, nil
}

func contextCueEndsNearDuration(raw []byte, duration float64) (bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return false, nil
	}
	var cues []captions.Cue
	if err := json.Unmarshal(trimmed, &cues); err != nil {
		return false, fmt.Errorf("transcript cues: %w", err)
	}
	limit := duration - transcription.EndSlackSeconds
	for _, c := range cues {
		if c.End >= limit {
			return true, nil
		}
	}
	return false, nil
}

type contextChunkBatch struct {
	deferScoring   bool
	dbc            *db.DatabaseConnection
	job            *db.MlJob
	ollama         *mlcore.Ollama
	modelName      string
	modelDigest    string
	sourceQuery    string
	transcriptHash string
	video          *db.Video
	timeline       *analysistimeline.Timeline
	peaks          []int16
	setID          pgtype.UUID
	chunkIndex     int
	windows        []mlcore.Window
}

// publishContextChunk inserts one chunk, then snaps and scores it.
// runTopicBackfill picks up topic_resolved_at IS NULL after commit, including
// live windows and final replacements. Keep that work off the inference lane.
// The insert transaction commits before those steps. A failure leaves windows
// already committed for this and earlier chunks in place.
func publishContextChunk(ctx context.Context, batch contextChunkBatch) error {
	if batch.job == nil || batch.dbc == nil {
		return fmt.Errorf("context chunk publish is missing its job")
	}
	if _, live := contextwindow.LiveJob(batch.job); live {
		// Publish the bounded interval in one guarded transaction after all
		// model subchunks are saved. Never stale neighboring live intervals.
		return nil
	}
	q, tx, err := batch.dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: batch.job.ID, LeaseToken: batch.job.LeaseToken}); err != nil {
		return leaseLost(err)
	}
	// Upsert on (set_id, ordinal). Do not mark generated windows stale here.
	_, shortIDs, err := insertContextChunkWindows(ctx, q, batch)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	// The final pass queues refine_boundaries and clip_judgment on the
	// reconciled IDs. For DVR and long archives, don't delay coverage by
	// scoring each provisional short on a row that will be superseded.
	if batch.deferScoring {
		return nil
	}
	read := batch.dbc.Queries(ctx)
	for _, id := range shortIDs {
		row, err := read.GetContextWindow(ctx, id)
		if err != nil {
			return err
		}
		if err := snapContextShort(ctx, read, row, batch.video, batch.timeline, batch.peaks); err != nil {
			return err
		}
	}
	if len(shortIDs) == 0 {
		return nil
	}
	provider, digest, err := contextChunkJudge(ctx, batch.ollama, batch.modelName, batch.modelDigest)
	if err != nil {
		return err
	}
	if provider == nil {
		return nil
	}
	events, speech := contextClipEvidence(batch.timeline)
	for _, id := range shortIDs {
		row, err := read.GetContextWindow(ctx, id)
		if err != nil {
			return err
		}
		if err := scoreContextShort(ctx, batch.dbc, read, batch.job, row, batch.timeline, batch.transcriptHash, provider, digest, events, speech); err != nil {
			return err
		}
	}
	return nil
}

func insertContextChunkWindows(ctx context.Context, q *db.Queries, batch contextChunkBatch) ([]contextPlacedParent, []pgtype.UUID, error) {
	videoID := batch.job.VideoID
	var shortIDs []pgtype.UUID
	var placed []contextPlacedParent
	parentN := 0
	shortN := 0
	insertShort := func(s mlcore.Window, parent pgtype.UUID) error {
		if s.End <= s.Start {
			return nil
		}
		row, err := insertGeneratedWindow(ctx, q, videoID, batch.setID, batch.sourceQuery, s, "short", parent, contextBatchOrdinal(batch.chunkIndex, shortN, true))
		if err != nil {
			return fmt.Errorf("insert short %d.%d: %w", batch.chunkIndex, shortN, err)
		}
		shortN++
		if row != nil {
			shortIDs = append(shortIDs, row.ID)
		}
		return nil
	}
	for _, w := range batch.windows {
		if w.Kind == "short" || w.End <= w.Start {
			continue
		}
		row, err := insertGeneratedWindow(ctx, q, videoID, batch.setID, batch.sourceQuery, w, "window", pgtype.UUID{}, contextBatchOrdinal(batch.chunkIndex, parentN, false))
		if err != nil {
			return nil, nil, fmt.Errorf("insert window %d.%d: %w", batch.chunkIndex, parentN, err)
		}
		parentN++
		if row == nil {
			continue
		}
		placed = append(placed, contextPlacedParent{id: row.ID, start: w.Start, end: w.End})
		for _, s := range w.Shorts {
			if err := insertShort(s, row.ID); err != nil {
				return nil, nil, err
			}
		}
	}
	for _, w := range batch.windows {
		if w.Kind != "short" {
			continue
		}
		if err := insertShort(w, containingContextParent(placed, w)); err != nil {
			return nil, nil, err
		}
	}
	return placed, shortIDs, nil
}

type contextPlacedParent struct {
	id         pgtype.UUID
	start, end float64
}

func containingContextParent(parents []contextPlacedParent, w mlcore.Window) pgtype.UUID {
	if w.End <= w.Start {
		return pgtype.UUID{}
	}
	mid := (w.Start + w.End) / 2
	for _, p := range parents {
		if mid >= p.start && mid <= p.end {
			return p.id
		}
	}
	return pgtype.UUID{}
}

func contextWaveformPeaks(ctx context.Context, video *db.Video) []int16 {
	if video == nil {
		return nil
	}
	path, cleanup := resolveVideoPath(ctx, video, envOr("DOWNLOADS_DIR", "/downloads"))
	if cleanup != nil {
		defer cleanup()
	}
	if path == "" || strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(path), "waveform", "peaks.i16"))
	if err != nil {
		return nil
	}
	return waveform.DecodeI16LE(b)
}

func snapContextShort(ctx context.Context, q *db.Queries, row *db.GetContextWindowRow, video *db.Video, timeline *analysistimeline.Timeline, peaks []int16) error {
	if row == nil || row.Stale || row.OverrideBounds || row.Origin != "generated" || row.Kind != "short" {
		return nil
	}
	originalStart, originalEnd := row.StartTs, row.EndTs
	if row.GeneratedStartTs != nil && row.GeneratedEndTs != nil {
		originalStart, originalEnd = *row.GeneratedStartTs, *row.GeneratedEndTs
	}
	var cues []analysistimeline.Cue
	var turns []analysistimeline.Turn
	var events []analysistimeline.Event
	if timeline != nil {
		cues = timeline.Cues
		turns = timeline.Turns
		events = timeline.Events
	}
	semStart, semEnd, ok := cueSpan(cues, int(row.CueStart), int(row.CueEnd))
	if !ok {
		return setShortRefinementReason(ctx, q, row.ID, "kept_original_missing_cue_span")
	}
	var duration *int32
	if video != nil {
		duration = video.DurationSeconds
	}
	start, end, quality, reason, ok := refineShortBounds(originalStart, originalEnd, semStart, semEnd, turns, events, peaks, duration)
	if !ok {
		return setShortRefinementReason(ctx, q, row.ID, reason)
	}
	if start == originalStart && end == originalEnd && reason == "unchanged" {
		return nil
	}
	updated, err := q.UpdateRefinedShortBounds(ctx, &db.UpdateRefinedShortBoundsParams{
		ID: row.ID, StartTs: start, EndTs: end, BoundaryQuality: quality, BoundaryReason: reason,
	})
	if err != nil {
		return err
	}
	if updated != 1 {
		return setShortRefinementReason(ctx, q, row.ID, "kept_original_parent_limit")
	}
	return nil
}

func contextChunkJudge(ctx context.Context, ollama *mlcore.Ollama, modelName, modelDigest string) (clipjudge.Provider, string, error) {
	name := strings.ToLower(strings.TrimSpace(runtimecfg.String(ctx, "clip_judgment.provider")))
	if name == "" {
		name = "ollama"
	}
	switch name {
	case "off":
		return nil, "", nil
	case "jev":
		model := strings.TrimSpace(runtimecfg.String(ctx, "clip_judgment.jev_model"))
		if model == "" {
			model = "jev-latest"
		}
		return clipjudge.NewJevProvider(model, envOr("TYPESAFE_API_KEY", ""), nil), "jev:" + model, nil
	case "ollama":
		modelName = strings.TrimSpace(modelName)
		if modelName == "" {
			return nil, "", fmt.Errorf("waiting_model: clip judgment model is not configured")
		}
		if strings.TrimSpace(modelDigest) == "" {
			modelDigest = modelName
		}
		local := ollama
		if ollama != nil {
			local = ollama.ForJob(modelName)
		}
		return localClipJudge(local, modelName, contextClipJudgeSystem), modelDigest, nil
	default:
		return nil, "", fmt.Errorf("unsupported clip judgment provider %q", name)
	}
}

func contextClipEvidence(timeline *analysistimeline.Timeline) ([]clipjudge.Event, []clipjudge.Interval) {
	if timeline == nil {
		return nil, nil
	}
	events := make([]clipjudge.Event, 0, len(timeline.Events))
	for _, e := range timeline.Events {
		events = append(events, clipjudge.Event{Start: e.Start, End: e.End, Kind: e.Kind, ScorePeak: e.ScorePeak, ScoreMean: e.ScoreMean})
	}
	speech := make([]clipjudge.Interval, 0, len(timeline.Cues))
	for _, cue := range timeline.Cues {
		speech = append(speech, clipjudge.Interval{Start: cue.Start, End: cue.End})
	}
	return events, speech
}

func contextShortCandidate(row *db.GetContextWindowRow, timeline *analysistimeline.Timeline) (clipjudge.Candidate, bool) {
	if row == nil || !row.ID.Valid || row.Kind != "short" || timeline == nil {
		return clipjudge.Candidate{}, false
	}
	if row.EndTs-row.StartTs < 8 || row.EndTs-row.StartTs > 45 {
		return clipjudge.Candidate{}, false
	}
	c := clipjudge.Candidate{WindowID: row.ID.String(), Start: row.StartTs, End: row.EndTs}
	speakers := map[string]struct{}{}
	var lines []string
	for _, cue := range timeline.Cues {
		if cue.End <= row.StartTs || cue.Start >= row.EndTs {
			continue
		}
		lines = append(lines, formatClipCue(cue))
		for _, speaker := range cue.Speakers {
			if strings.TrimSpace(speaker) != "" {
				speakers[speaker] = struct{}{}
			}
		}
		if cue.Speaker != "" {
			speakers[cue.Speaker] = struct{}{}
		}
	}
	c.Transcript = strings.Join(lines, "\n")
	if c.Transcript == "" {
		return clipjudge.Candidate{}, false
	}
	for speaker := range speakers {
		c.Speakers = append(c.Speakers, speaker)
	}
	sort.Strings(c.Speakers)
	return c, true
}

func scoreContextShort(ctx context.Context, dbc *db.DatabaseConnection, q *db.Queries, job *db.MlJob, row *db.GetContextWindowRow, timeline *analysistimeline.Timeline, transcriptHash string, provider clipjudge.Provider, modelDigest string, events []clipjudge.Event, speech []clipjudge.Interval) error {
	if provider == nil || row == nil || row.Stale || row.Kind != "short" {
		return nil
	}
	candidate, ok := contextShortCandidate(row, timeline)
	if !ok {
		return nil
	}
	timelineHash := ""
	if timeline != nil {
		timelineHash = timeline.Fingerprint
	}
	inputHash := clipJudgmentInputHash(timelineHash, transcriptHash, candidate)
	_, err := q.GetCurrentClipJudgment(ctx, &db.GetCurrentClipJudgmentParams{
		WindowID: row.ID, InputHash: inputHash, TimelineHash: timelineHash, TranscriptHash: transcriptHash,
		Provider: provider.Name(), ModelDigest: modelDigest, RubricVersion: clipjudge.RubricVersion,
	})
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	result, err := provider.Evaluate(ctx, candidate)
	if errors.Is(err, clipjudge.ErrInvalidResponse) {
		// A bad optional clip score must not block chapter publication.
		slog.Warn("context short left unscored", "job_id", job.ID.String(), "window_id", row.ID.String(), "error", err)
		return nil
	}
	if err != nil {
		return err
	}
	features := clipjudge.AudioFeatures(row.StartTs, row.EndTs, events, speech)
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
	return saveFencedClipJudgment(ctx, dbc, job, row.ID, inputHash, transcriptHash, row.TranscriptVersion,
		provider.Name(), modelDigest, row.StartTs, row.EndTs, featureJSON, judgments, rank, timelineHash, result.Model)
}
