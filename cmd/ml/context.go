package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/modelruntime"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/topics"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func enqueueDemandContext(ctx context.Context, dbc *db.DatabaseConnection) error {
	if runtimecfg.Bool(ctx, "ml.paused") {
		return nil
	}
	// Paused rows are left paused: an operator clear or agent pause must stick.
	return dbc.Queries(ctx).EnqueueDemandContextJobs(ctx, &db.EnqueueDemandContextJobsParams{
		ModelDigest:        "",
		PromptVersion:      mlcore.PromptVersion,
		IncludeRecentFiles: runtimecfg.Bool(ctx, "ml.catchup"),
	})
}

func deferArchiveScoring(video *db.Video, history []*db.ListLiveContextJobsRow) bool {
	// Long archive jobs yield the GPU often. Keep every completed chapter
	// available without scoring the same shorts at each restart.
	if video.DurationSeconds != nil && *video.DurationSeconds > transcription.LongFileSeconds {
		return true
	}
	for _, job := range history {
		if job.Status == "succeeded" {
			return true
		}
	}
	return false
}

func canReplaceContext(job *db.MlJob) bool {
	return job.Kind == plugin.KindContext && job.TranscriptHash != "" && job.RetryInstructions == "" &&
		job.PromptVersion == mlcore.PromptVersion && !strings.HasPrefix(job.InputHash, "live-context:")
}

// Only a change to the selected transcript warrants a new archive job.
// A speaker/asset refresh or a finished set can also supersede the old job.
func replacementContext(job *db.MlJob, hash string) *db.EnqueueMLJobParams {
	if !canReplaceContext(job) || hash == "" || job.TranscriptHash == hash {
		return nil
	}
	return &db.EnqueueMLJobParams{
		VideoID: job.VideoID, Kind: plugin.KindContext, Priority: job.Priority,
		TranscriptHash: hash, PromptVersion: mlcore.PromptVersion,
	}
}

// Run inside the fenced completion transaction. Explicit retries and live
// intervals retain their own scheduling and prompt identities.
func queueReplacementContext(ctx context.Context, q *db.Queries, job *db.MlJob) error {
	video, err := q.GetVideoByID(ctx, job.VideoID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && video.IngestOpen) {
		return nil
	}
	if err != nil {
		return err
	}
	state, err := q.TranscriptRangeState(ctx, job.VideoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if next := replacementContext(job, state.Fingerprint); next != nil {
		return q.EnqueueMLJob(ctx, next)
	}
	return nil
}

func handleContextWindows(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, ollama *mlcore.Ollama, primary string, challengers []string) error {
	q := dbc.Queries(ctx)
	window, live := contextwindow.LiveJob(job)
	promptVersion := contextwindow.GenerationVersion(job.PromptVersion)
	videoID := job.VideoID
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		return fmt.Errorf("source video: %w", err)
	}
	if video.TenantID.Valid && video.TenantID.Bytes != [16]byte{} {
		// Hosted workers may run without the Live plugin registered; the source
		// video remains the authoritative workspace scope.
		ctx = plugin.WithTenantScope(ctx, video.TenantID.String(), true)
	} else if plugin.LiveIngest() != nil {
		if !video.TenantID.Valid || video.TenantID.Bytes == [16]byte{} {
			return fmt.Errorf("wiki tenant is required for Live context generation")
		}
	}
	if video.IngestOpen != live {
		return mlcore.ErrSuperseded
	}
	hash := job.TranscriptHash
	if !live {
		if err := maybeEnqueueAudioEvents(ctx, dbc, job.VideoID); err != nil {
			slog.Warn("enqueue audio events for context", "video_id", uuidString(job.VideoID), "error", err)
		}
		hash, err = q.GetTranscriptFingerprint(ctx, videoID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("waiting_assets: transcript fingerprint missing")
			}
			return fmt.Errorf("transcript fingerprint: %w", err)
		}
		if job.TranscriptHash != "" && job.TranscriptHash != hash {
			return mlcore.ErrSuperseded
		}
	}
	trRow, terr := q.GetVideoTranscript(ctx, videoID)
	if terr != nil {
		if errors.Is(terr, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: transcript missing")
		}
		return fmt.Errorf("transcript: %w", terr)
	}
	var timeline *analysistimeline.Timeline
	if live {
		timeline, err = liveContextTimeline(ctx, q, window, job, video, trRow)
	} else {
		var spokenDuration float64
		if video != nil && video.DurationSeconds != nil {
			spokenDuration = float64(*video.DurationSeconds)
		}
		if err := contextTranscriptFinished(trRow, spokenDuration); err != nil {
			return err
		}
		timeline, err = loadAnalysisTimeline(ctx, q, videoID)
	}
	if err != nil {
		return fmt.Errorf("analysis timeline: %w", err)
	}
	if job.InputHash != "" && job.InputHash != timeline.Fingerprint {
		return mlcore.ErrSuperseded
	}
	// Match the prompt directly to the validated timeline. Positional joins
	// with unfiltered captions shift every speaker after an invalid cue.
	cues := make([]mlcore.Cue, 0, len(timeline.Cues))
	for _, c := range timeline.Cues {
		cues = append(cues, mlcore.Cue{ID: c.ID, Start: c.Start, End: c.End, Text: c.Text, Speaker: c.Speaker, Speakers: c.Speakers, Spans: c.Spans})
	}
	skipZones, err := deadzone.Spans(ctx, q, videoID)
	if err != nil {
		return err
	}
	cues = cuesOutsideZones(cues, skipZones)
	if len(cues) == 0 {
		return fmt.Errorf("transcript has no cues")
	}

	if !modelruntime.WorkspacePreferences(ctx, dbc).AllowAlternate {
		challengers = nil
	}
	modelName, digest, release, err := acquireRunnableContextModel(ctx, ollama, primary, challengers)
	if err != nil {
		return err
	}
	defer release()
	job.ModelDigest = digest
	job.PromptVersion = promptVersion
	if existing, gerr := q.GetContextWindowSetByKey(ctx, &db.GetContextWindowSetByKeyParams{
		VideoID: videoID, TranscriptHash: hash, ModelDigest: digest, PromptVersion: promptVersion, InputHash: timeline.Fingerprint,
	}); gerr == nil && existing != nil && existing.Status == "succeeded" {
		return mlcore.ErrSuperseded
	} else if gerr != nil && !errors.Is(gerr, pgx.ErrNoRows) {
		return gerr
	}
	set, err := q.CreateContextWindowSet(ctx, &db.CreateContextWindowSetParams{
		VideoID:        videoID,
		TranscriptHash: hash,
		ModelDigest:    digest,
		PromptVersion:  promptVersion,
		InputHash:      timeline.Fingerprint,
		Status:         "processing",
		Metrics:        []byte(`{}`),
	})
	if err != nil {
		return fmt.Errorf("create context window set: %w", err)
	}
	if set.Status == "succeeded" {
		return mlcore.ErrSuperseded
	}

	topicStore := topics.New(dbc)
	if !live {
		if err := topicStore.SeedWiki(ctx); err != nil {
			slog.Warn("topic wiki seed", "error", err)
		}
	}
	catalog := topics.CatalogPrompt(ctx, q)
	dateLine := contextDateLine(video, time.Now())
	extra := 256 + mlcore.EstimateTokens(dateLine)
	if catalog != "" {
		extra += mlcore.EstimateTokens(catalog) + 64
	}
	if job.RetryInstructions != "" {
		extra += mlcore.EstimateTokens(job.RetryInstructions) + 256
	}
	target := mlcore.CueChunkTarget(mlcore.SystemPrompt(), extra)
	overlap := target / 10
	if live {
		overlap = 0
	}
	if overlap > mlcore.DefaultOverlapTokens {
		overlap = mlcore.DefaultOverlapTokens
	}
	var audioEvidence []mlcore.AudioEvidence
	for _, e := range timeline.Events {
		if deadzone.PointInside((e.Start+e.End)/2, skipZones) {
			continue
		}
		audioEvidence = append(audioEvidence, mlcore.AudioEvidence{ID: len(audioEvidence) + 1, Start: e.Start, End: e.End, Kind: e.Kind, ScorePeak: e.ScorePeak, ScoreMean: e.ScoreMean})
	}
	var pictures []mlcore.PictureEvidence
	for _, p := range timeline.Pictures {
		if deadzone.PointInside(p.At, skipZones) {
			continue
		}
		pictures = append(pictures, mlcore.PictureEvidence{ID: len(pictures) + 1, At: p.At, Kind: p.Kind, Score: p.Score})
	}
	chunks := mlcore.ChunkTimeline(cues, audioEvidence, pictures, target, overlap)
	for i, ch := range chunks {
		if ch.BudgetExceeded {
			_ = q.UpdateContextWindowSet(ctx, &db.UpdateContextWindowSetParams{ID: set.ID, Status: "failed", Metrics: mustJSON(map[string]any{"error": "analysis evidence exceeds prompt budget", "chunk": i + 1, "tokens": ch.TokenCount, "target": target})})
			return fmt.Errorf("analysis evidence exceeds prompt budget in chunk %d (%d > %d tokens)", i+1, ch.TokenCount, target)
		}
	}
	slog.Info("context windows starting", "video_id", uuidString(videoID), "job_id", uuidString(job.ID), "chunks", len(chunks), "cues", len(cues), "model", modelName)
	reportContextProgress(ctx, q, job, 0, len(chunks), 0, fmt.Sprintf("Starting %d chunks · %d cues", len(chunks), len(cues)))
	sourceQuery := "ml:" + modelName + ":" + promptVersion
	var peaks []int16
	var deferScoring bool
	published := make(map[int32]bool)
	if !live {
		deferScoring = deferArchiveScoring(video, nil)
		rows, err := q.ListContextWindowsByVideo(ctx, videoID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.SetID == set.ID {
				published[row.Ordinal] = true
			}
			if strings.Contains(row.SourceQuery, ":"+contextwindow.PrefixPromptVersion+":chunk:") {
				deferScoring = true
			}
		}
		// Clearing provisional windows leaves the live jobs intact. Still
		// defer clip scoring to the reconciled archive in that case.
		if !deferScoring {
			history, err := q.ListLiveContextJobs(ctx, videoID)
			if err != nil {
				return err
			}
			deferScoring = deferArchiveScoring(video, history)
		}
		if !deferScoring {
			peaks = contextWaveformPeaks(ctx, video)
		}
	}
	var generated []mlcore.Window
	for i, ch := range chunks {
		var saved []mlcore.Window
		checkpoint, cerr := q.GetContextChunk(ctx, &db.GetContextChunkParams{SetID: set.ID, Ordinal: int32(i)})
		if cerr == nil {
			if err := json.Unmarshal(checkpoint, &saved); err != nil {
				return err
			}
			// Each chunk inserts all its rows atomically. The checkpoint is
			// saved separately, so replay it only if publication was missed.
			if deferScoring && published[contextBatchOrdinal(i, 0, false)] {
				generated = append(generated, saved...)
				reportContextProgress(ctx, q, job, i+1, len(chunks), len(generated), fmt.Sprintf("Resumed · %d/%d chunks published", i+1, len(chunks)))
				continue
			}
			if err := publishContextChunk(ctx, contextChunkBatch{
				dbc: dbc, job: job, ollama: ollama, deferScoring: deferScoring,
				modelName: modelName, modelDigest: digest, sourceQuery: sourceQuery,
				transcriptHash: hash, video: video, timeline: timeline, peaks: peaks,
				setID: set.ID, chunkIndex: i, windows: saved,
			}); err != nil {
				return err
			}
			generated = append(generated, saved...)
			reportContextProgress(ctx, q, job, i+1, len(chunks), len(generated), fmt.Sprintf("Resumed · %d/%d chunks already saved", i+1, len(chunks)))
			continue
		}
		if !errors.Is(cerr, pgx.ErrNoRows) {
			return cerr
		}
		msg := fmt.Sprintf("Generating chunk %d/%d (cues c%04d–c%04d)", i+1, len(chunks), ch.StartID, ch.EndID)
		slog.Info("context windows chunk", "job_id", uuidString(job.ID), "chunk", i+1, "chunks", len(chunks), "cue_start", ch.StartID, "cue_end", ch.EndID, "windows", len(generated))
		reportContextProgress(ctx, q, job, i, len(chunks), len(generated), msg)
		if deferScoring && i > 0 {
			// A word repair can commit while a long archive is in flight.
			// Compare the revision first so unchanged chunks never hash the
			// whole transcript. Keep the final publication fence below.
			current, err := q.GetVideoByID(ctx, videoID)
			if err != nil {
				return err
			}
			if current.TranscriptVersion != video.TranscriptVersion {
				currentHash, err := q.GetTranscriptFingerprint(ctx, videoID)
				if err != nil {
					return err
				}
				if currentHash != hash {
					return mlcore.ErrSuperseded
				}
				video.TranscriptVersion = current.TranscriptVersion
			}
		}
		// Rebuild visual search and cue bounds for each part of a split retry.
		prompt := func(ch mlcore.Chunk) string {
			if timeline.VisualSource == "present" && timeline.VisualModel != "" {
				extra, merr := visualMatchText(ctx, q, videoID, timeline.VisualModel, ch)
				if merr != nil {
					slog.Warn("visual search for context", "video_id", uuidString(videoID), "chunk", i+1, "error", merr)
				} else if extra != "" {
					merged := extra
					if ch.VisualText != "" {
						merged = ch.VisualText + "\n\n" + extra
					}
					if mlcore.EstimateTokens(ch.Text)+mlcore.EstimateTokens(ch.EventText)+mlcore.EstimateTokens(merged) <= target {
						ch.VisualText = merged
					}
				}
			}
			user := fmt.Sprintf("Chunk %d/%d (cues c%04d–c%04d):\n%s", i+1, len(chunks), ch.StartID, ch.EndID, ch.Text)
			if ch.EventText != "" {
				user += "\n\n" + ch.EventText
			}
			if ch.VisualText != "" {
				user += "\n\n" + ch.VisualText
			}
			if catalog != "" {
				user = catalog + "\n\n" + user
			}
			user = dateLine + "\n\n" + user
			if job.RetryInstructions != "" {
				user = "Review guidance from the user (use it to focus the summary, never invent speech or override the output schema):\n" + job.RetryInstructions + "\n\nTranscript evidence:\n" + user
			}
			return user
		}
		var gerr error
		saved, gerr = ollama.GenerateChunkWindows(ctx, modelName, ch, prompt)
		if gerr != nil {
			_ = q.UpdateContextWindowSet(ctx, &db.UpdateContextWindowSetParams{
				ID: set.ID, Status: statusForErr(gerr), Metrics: mustJSON(map[string]any{"error": gerr.Error()}),
			})
			return gerr
		}
		if err := saveFencedContextChunk(ctx, dbc, job, set.ID, int32(i), mustJSON(saved)); err != nil {
			return err
		}
		// Commit this chunk before the next model call. A later failure leaves these rows.
		if err := publishContextChunk(ctx, contextChunkBatch{
			dbc: dbc, job: job, ollama: ollama, deferScoring: deferScoring,
			modelName: modelName, modelDigest: digest, sourceQuery: sourceQuery,
			transcriptHash: hash, video: video, timeline: timeline, peaks: peaks,
			setID: set.ID, chunkIndex: i, windows: saved,
		}); err != nil {
			return err
		}
		if err := resetMLJobYields(ctx, q, job); err != nil {
			return err
		}
		if err := resetMLJobTransportFailures(ctx, q, job); err != nil {
			return err
		}
		generated = append(generated, saved...)
		reportContextProgress(ctx, q, job, i+1, len(chunks), len(generated), fmt.Sprintf("Saved chunk %d/%d · %d windows so far", i+1, len(chunks), len(generated)))
		// The batch already in the model is saved. The next one waits while an
		// open caption span or speaker model needs the card.
		if i+1 < len(chunks) {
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
			kind, id, yield, yerr := gpuJobShouldYield(ctx, q, "context_windows", job.Priority)
			if yerr != nil {
				return yerr
			}
			if yield {
				if err := bumpMLJobYields(ctx, q, job); err != nil {
					return err
				}
				return peerYield(kind, id, yieldBackoff(job.Checkpoint))
			}
		}
	}

	if live {
		return publishLiveContext(ctx, window, contextChunkBatch{
			dbc: dbc, job: job, modelName: modelName, sourceQuery: sourceQuery,
			transcriptHash: hash, video: video, timeline: timeline, setID: set.ID, windows: generated,
		})
	}

	// Inference runs outside a transaction. Only publication holds locks; a
	// superseded worker or changed transcript cannot publish stale results.
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
		return leaseLost(err)
	}
	if _, err = q.LockVideoForContext(ctx, videoID); err != nil {
		return err
	}
	if err = q.LockTranscriptForContext(ctx, videoID); err != nil {
		return err
	}
	currentHash, err := q.GetTranscriptFingerprint(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: transcript fingerprint missing")
		}
		return fmt.Errorf("transcript fingerprint: %w", err)
	}
	if hash != currentHash {
		return mlcore.ErrSuperseded
	}
	currentTimeline, err := loadAnalysisTimeline(ctx, q, videoID)
	if err != nil {
		return err
	}
	if currentTimeline.Fingerprint != timeline.Fingerprint {
		return mlcore.ErrSuperseded
	}
	prevRows, err := q.ListContextWindowsByVideo(ctx, videoID)
	if err != nil {
		return err
	}
	prevAll := windowsFromRows(prevRows)
	var prev, prevShorts []mlcore.Window
	for _, old := range prevAll {
		if old.Kind == "short" {
			prevShorts = append(prevShorts, old)
		} else {
			prev = append(prev, old)
		}
	}
	sameHash := previousSetSameHash(ctx, q, videoID, set.ID, hash)

	duration := mlcore.DurationFromCues(cues)
	if video != nil && video.DurationSeconds != nil && *video.DurationSeconds > 0 {
		duration = float64(*video.DurationSeconds)
	}
	parents, shorts := mlcore.FlattenGenerated(generated)
	reconciled := mlcore.Reconcile(parents, duration)
	reconciled = mlcore.ApplyOverrides(reconciled, prev, sameHash)
	if sameHash {
		for _, old := range prev {
			if old.Stale || (!old.OverrideBounds && !old.OverrideTitle && !old.OverrideSummary) {
				continue
			}
			preserved := false
			for _, w := range reconciled {
				if (!old.OverrideBounds || (w.Start == old.Start && w.End == old.End)) && (!old.OverrideTitle || w.Title == old.Title) && (!old.OverrideSummary || w.Summary == old.Summary) {
					preserved = true
					break
				}
			}
			if !preserved {
				return fmt.Errorf("manual context edit could not be reconciled; previous generation retained")
			}
		}
	} else if err := q.MarkOverrideWindowsStale(ctx, videoID); err != nil {
		return err
	}
	if err := mlcore.WindowsCovered(reconciled, duration); err != nil {
		return fmt.Errorf("generation incomplete; previous generation retained: %w", err)
	}
	shorts = mlcore.PreserveShortOverrides(shorts, prevShorts, reconciled, duration, sameHash)
	reconciled = mlcore.AttachShorts(reconciled, shorts)
	if sameHash {
		for _, old := range prevShorts {
			if old.Stale || (!old.OverrideBounds && !old.OverrideTitle && !old.OverrideSummary) {
				continue
			}
			preserved := false
			for _, parent := range reconciled {
				for _, short := range parent.Shorts {
					if (!old.OverrideBounds || (short.Start == old.Start && short.End == old.End)) && (!old.OverrideTitle || short.Title == old.Title) && (!old.OverrideSummary || short.Summary == old.Summary) {
						preserved = true
						break
					}
				}
			}
			if !preserved {
				return fmt.Errorf("manual short edit could not be reconciled; previous generation retained")
			}
		}
	}

	if err := q.MarkGeneratedWindowsStale(ctx, &db.MarkGeneratedWindowsStaleParams{
		VideoID: videoID, ExceptSetID: pgtype.UUID{},
	}); err != nil {
		return err
	}

	skipAtPublish, skipErr := deadzone.Spans(ctx, q, videoID)
	if skipErr != nil {
		return skipErr
	}
	reconciled = clipReconciledWindows(reconciled, skipAtPublish)
	shortN := 0
	for i, w := range reconciled {
		if w.End <= w.Start {
			continue
		}
		parent, ierr := insertGeneratedWindow(ctx, q, videoID, set.ID, sourceQuery, w, "window", pgtype.UUID{}, int32(i+1))
		if ierr != nil {
			return fmt.Errorf("insert window %d: %w", i, ierr)
		}
		for j, s := range w.Shorts {
			if s.End <= s.Start {
				continue
			}
			shortN++
			if _, serr := insertGeneratedWindow(ctx, q, videoID, set.ID, sourceQuery, s, "short", parent.ID, 10000+int32(shortN)); serr != nil {
				return fmt.Errorf("insert short %d.%d: %w", i, j, serr)
			}
		}
	}

	metrics := mustJSON(map[string]any{
		"chunks":    len(chunks),
		"windows":   len(reconciled),
		"shorts":    shortN,
		"model":     modelName,
		"digest":    digest,
		"cues":      len(cues),
		"same_hash": sameHash,
	})
	if err := q.UpdateContextWindowSet(ctx, &db.UpdateContextWindowSetParams{
		ID: set.ID, Status: "succeeded", Metrics: metrics,
	}); err != nil {
		return err
	}

	// Enqueue inside the publication transaction. A separate plugin queue
	// transaction here would wait on the video lock held until Commit and
	// deadlock the worker; the durable DB row commits atomically with output.
	if err := q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{
		VideoID: videoID, Kind: plugin.KindRefine, Priority: 50,
		TranscriptHash: hash, ModelDigest: digest, PromptVersion: promptVersion, InputHash: timeline.Fingerprint,
	}); err != nil {
		return fmt.Errorf("enqueue refine_boundaries: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	// Refresh counts on topics whose windows went stale. runTopicBackfill
	// binds the new parents and promotes stubs independently of this job.
	if err := topicStore.RefreshVideoTags(ctx, videoID); err != nil {
		slog.Warn("refresh video topic tags", "video_id", uuidString(videoID), "error", err)
	}
	return nil
}

func cuesOutsideZones(cues []mlcore.Cue, zones []deadzone.Span) []mlcore.Cue {
	if len(zones) == 0 {
		return cues
	}
	out := make([]mlcore.Cue, 0, len(cues))
	for _, cue := range cues {
		if deadzone.PointInside(cue.Start, zones) {
			continue
		}
		out = append(out, cue)
	}
	return out
}

func clipReconciledWindows(windows []mlcore.Window, zones []deadzone.Span) []mlcore.Window {
	if len(zones) == 0 {
		return windows
	}
	out := make([]mlcore.Window, 0, len(windows))
	for _, w := range windows {
		start, end, ok := deadzone.ClipSpan(w.Start, w.End, zones)
		if !ok {
			continue
		}
		w.Start, w.End = start, end
		shorts := make([]mlcore.Window, 0, len(w.Shorts))
		for _, s := range w.Shorts {
			if deadzone.PointInside(s.Start, zones) {
				continue
			}
			ss, se, sok := deadzone.ClipSpan(s.Start, s.End, zones)
			if !sok {
				continue
			}
			s.Start, s.End = ss, se
			shorts = append(shorts, s)
		}
		w.Shorts = shorts
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

func contextDateLine(video *db.Video, now time.Time) string {
	uploaded := "unknown"
	if video != nil && video.UploadDate.Valid {
		uploaded = video.UploadDate.Time.Format("2006-01-02")
	}
	return "Today is " + now.Format("2006-01-02") + ". This video's upload date is " + uploaded + ". If a year matters, use that upload date or a year spoken in the transcript. Do not assume 2024."
}

func reportContextProgress(ctx context.Context, q *db.Queries, job *db.MlJob, chunk, chunks, windows int, message string) {
	slog.Info("context windows progress", "job_id", uuidString(job.ID), "chunk", chunk, "chunks", chunks, "windows", windows, "message", message)
	raw, err := json.Marshal(map[string]any{"phase": "chunk", "chunk": chunk, "chunks": chunks, "windows": windows, "message": message})
	if err != nil {
		return
	}
	if _, err := q.UpdateMLJobProgress(ctx, &db.UpdateMLJobProgressParams{Checkpoint: raw, ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
		slog.Warn("context progress write failed", "job_id", uuidString(job.ID), "error", err)
	}
}

func saveFencedContextChunk(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, setID pgtype.UUID, ordinal int32, output []byte) error {
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
		return leaseLost(err)
	}
	if err = q.SaveContextChunk(ctx, &db.SaveContextChunkParams{SetID: setID, Ordinal: ordinal, Output: output}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func previousSetSameHash(ctx context.Context, q *db.Queries, videoID, currentSet pgtype.UUID, hash string) bool {
	sets, err := q.ListContextWindowSetsForVideo(ctx, videoID)
	if err != nil {
		return true
	}
	for _, s := range sets {
		if s == nil || s.ID == currentSet {
			continue
		}
		return s.TranscriptHash == hash
	}
	return true
}

func insertGeneratedWindow(ctx context.Context, q *db.Queries, videoID, setID pgtype.UUID, sourceQuery string, w mlcore.Window, kind string, parent pgtype.UUID, ordinal int32) (*db.ContextWindow, error) {
	evidence, _ := json.Marshal([]map[string]any{{"cue_start": w.CueStart, "cue_end": w.CueEnd}})
	topics := w.Topics
	if topics == nil {
		topics = []string{}
	}
	entities := w.Entities
	if entities == nil {
		entities = []string{}
	}
	hook := strings.TrimSpace(w.Hook)
	return q.InsertGeneratedContextWindow(ctx, &db.InsertGeneratedContextWindowParams{
		VideoID:               videoID,
		StartTs:               w.Start,
		EndTs:                 w.End,
		Title:                 w.Title,
		Summary:               w.Summary,
		Topics:                topics,
		Entities:              entities,
		SourceQuery:           sourceQuery,
		TranscriptCueEvidence: evidence,
		BoundaryQuality:       "cue",
		SetID:                 setID,
		Ordinal:               ordinal,
		CueStart:              int32(w.CueStart),
		CueEnd:                int32(w.CueEnd),
		GeneratedStartTs:      ptrFloat(w.GeneratedStart),
		GeneratedEndTs:        ptrFloat(w.GeneratedEnd),
		Confidence:            ptrFloat(w.Confidence),
		OverrideTitle:         w.OverrideTitle,
		OverrideSummary:       w.OverrideSummary,
		OverrideBounds:        w.OverrideBounds,
		Kind:                  kind,
		ParentID:              parent,
		Hook:                  hook,
	})
}

func windowsFromRows(rows []*db.ContextWindow) []mlcore.Window {
	out := make([]mlcore.Window, 0, len(rows))
	for _, r := range rows {
		if r == nil {
			continue
		}
		w := mlcore.Window{
			Start:           r.StartTs,
			End:             r.EndTs,
			Title:           r.Title,
			Summary:         r.Summary,
			Topics:          append([]string(nil), r.Topics...),
			Entities:        append([]string(nil), r.Entities...),
			CueStart:        int(r.CueStart),
			CueEnd:          int(r.CueEnd),
			OverrideTitle:   r.OverrideTitle,
			OverrideSummary: r.OverrideSummary,
			OverrideBounds:  r.OverrideBounds,
			Stale:           r.Stale,
			Kind:            r.Kind,
		}
		if r.GeneratedStartTs != nil && r.GeneratedEndTs != nil {
			w.GeneratedStart = *r.GeneratedStartTs
			w.GeneratedEnd = *r.GeneratedEndTs
			w.HasGeneratedSpan = true
		}
		if r.Confidence != nil {
			w.Confidence = *r.Confidence
		}
		out = append(out, w)
	}
	return out
}

func ptrFloat(v float64) *float64 { return &v }

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte(`{}`)
	}
	return b
}

func statusForErr(err error) string {
	if mlcore.IsWaiting(err) {
		return "waiting_model"
	}
	return "failed"
}

// acquireRunnableContextModel picks an installed model, skipping any that already
// killed llama-server, then canaries it. On infrastructure failure it tries the
// next smaller installed challenger in the same job.
func acquireRunnableContextModel(ctx context.Context, ollama *mlcore.Ollama, primary string, challengers []string) (modelName, digest string, release func(), err error) {
	skip := map[string]struct{}{}
	for {
		nextPrimary, nextChallengers := remainingContextModels(primary, challengers, skip)
		if nextPrimary == "" && len(nextChallengers) == 0 {
			return "", "", nil, fmt.Errorf("%w: no installed context model survived canary", mlcore.ErrWaitingModel)
		}
		modelName, digest, err = mlcore.PickInstalledModel(ctx, ollama, nextPrimary, nextChallengers)
		if err != nil {
			return "", "", nil, err
		}
		key := strings.ToLower(strings.TrimSpace(modelName))
		if _, dup := skip[key]; dup {
			return "", "", nil, fmt.Errorf("%w: %s still selected after infrastructure failure", mlcore.ErrWaitingModel, modelName)
		}
		skip[key] = struct{}{}
		release, err = ollama.ShareLoaded(ctx, modelName, digest, func() (func(), error) {
			rel, aerr := modelruntime.AcquireOllama(ctx, modelName)
			if aerr != nil {
				return nil, fmt.Errorf("waiting_model: %w", aerr)
			}
			return rel, nil
		})
		if err != nil {
			if errors.Is(err, mlcore.ErrInfrastructure) && (ollama.Resident() || modelruntime.IsGGUF(modelName)) {
				slog.Warn("context model unusable; trying smaller installed challenger", "model", modelName, "error", err)
				continue
			}
			return "", "", nil, err
		}
		return modelName, digest, release, nil
	}
}

func remainingContextModels(primary string, challengers []string, skip map[string]struct{}) (string, []string) {
	keep := func(name string) bool {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			return false
		}
		_, skipped := skip[name]
		return !skipped
	}
	if !keep(primary) {
		primary = ""
	}
	out := make([]string, 0, len(challengers))
	for _, c := range challengers {
		if keep(c) {
			out = append(out, c)
		}
	}
	return primary, out
}

func cuesInsidePrefix(cues []mlcore.Cue, limit float64) []mlcore.Cue {
	out := make([]mlcore.Cue, 0, len(cues))
	for _, cue := range cues {
		if cue.Start >= 0 && cue.End > cue.Start && cue.End <= limit {
			out = append(out, cue)
		}
	}
	return out
}

func timelineCuesInsidePrefix(cues []analysistimeline.Cue, limit float64) []analysistimeline.Cue {
	out := make([]analysistimeline.Cue, 0, len(cues))
	for _, cue := range cues {
		if cue.Start >= 0 && cue.End > cue.Start && cue.End <= limit {
			out = append(out, cue)
		}
	}
	return out
}
