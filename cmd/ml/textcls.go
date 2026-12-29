package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/textcls"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func textclsDigest(ctx context.Context, c *textcls.Client) (string, error) {
	sentiment := runtimecfg.String(ctx, "textcls.sentiment_model")
	toxicity := runtimecfg.String(ctx, "textcls.toxicity_model")
	var models []textcls.Model
	if c != nil && c.URL != "" {
		resp, err := c.Models(ctx)
		if err == nil {
			models = resp.Models
		}
	}
	return textcls.DigestForSettings(sentiment, toxicity, models), nil
}

func enqueueSpeechToneForVideo(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) error {
	if dbc == nil || !videoID.Valid {
		return nil
	}
	q := dbc.Queries(ctx)
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if err != nil || tr == nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil || video == nil || video.DurationSeconds == nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	if !transcription.TranscriptFinished(float64(*video.DurationSeconds), tr.Coverage, tr.Cues) {
		return nil
	}
	existing, err := q.ListMLJobsForVideo(ctx, videoID)
	if err != nil {
		return err
	}
	for _, row := range existing {
		if row == nil || row.Kind != plugin.KindSpeechTone {
			continue
		}
		switch row.Status {
		case "queued", "processing", "waiting_model", "waiting_assets", "retry_wait", "paused":
			return promoteOpenFollowOns(ctx, q, videoID)
		}
	}
	digest, err := textclsDigest(ctx, textcls.FromEnv())
	if err != nil {
		return err
	}
	hash, err := q.GetTranscriptFingerprint(ctx, videoID)
	if err != nil {
		return err
	}
	if err := plugin.Enqueue(ctx, plugin.Job{
		VideoID: uuid.UUID(videoID.Bytes).String(), Kind: plugin.KindSpeechTone, Priority: textcls.Priority,
		TranscriptHash: hash, ModelDigest: digest, PromptVersion: textcls.PromptVersion,
	}); err != nil {
		return err
	}
	return promoteOpenFollowOns(ctx, q, videoID)
}

func enqueueTextcls(ctx context.Context, dbc *db.DatabaseConnection) error {
	c := textcls.FromEnv()
	if c.URL == "" {
		return nil
	}
	digest, err := textclsDigest(ctx, c)
	if err != nil {
		return err
	}
	q := dbc.Queries(ctx)
	speechVideos, err := textcls.ListVideosNeedingSpeechTone(ctx, dbc.Pool, digest, 200)
	if err != nil {
		if strings.Contains(err.Error(), "speech_scores") || strings.Contains(err.Error(), "does not exist") {
			slog.Debug("textcls speech enqueue skipped", "error", err)
			return nil
		}
		return err
	}
	for _, videoID := range speechVideos {
		hash, herr := q.GetTranscriptFingerprint(ctx, videoID)
		if herr != nil {
			continue
		}
		tr, terr := q.GetVideoTranscript(ctx, videoID)
		if terr != nil || tr == nil {
			continue
		}
		video, verr := q.GetVideoByID(ctx, videoID)
		if verr != nil || video == nil || video.DurationSeconds == nil || !transcription.TranscriptFinished(float64(*video.DurationSeconds), tr.Coverage, tr.Cues) {
			continue
		}
		if e := plugin.Enqueue(ctx, plugin.Job{
			VideoID: uuid.UUID(videoID.Bytes).String(), Kind: plugin.KindSpeechTone, Priority: textcls.Priority,
			TranscriptHash: hash, ModelDigest: digest, PromptVersion: textcls.PromptVersion,
		}); e != nil {
			return e
		}
	}
	return nil
}

func handleCommentClassify(context.Context, *db.DatabaseConnection, *db.MlJob) error {
	if err := textclsUnavailable(); err != nil {
		return err
	}
	return nil
}

func handleSpeechTone(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob) error {
	if err := textclsUnavailable(); err != nil {
		return err
	}
	c := textcls.FromEnv()
	if c.URL == "" {
		return fmt.Errorf("%w: TEXTCLS_URL is not configured", mlcore.ErrWaitingModel)
	}
	q := dbc.Queries(ctx)
	hash, err := q.GetTranscriptFingerprint(ctx, job.VideoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: transcript fingerprint missing")
		}
		return err
	}
	if job.TranscriptHash != "" && job.TranscriptHash != hash {
		return mlcore.ErrSuperseded
	}
	tr, terr := q.GetVideoTranscript(ctx, job.VideoID)
	if terr != nil {
		if errors.Is(terr, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: transcript missing")
		}
		return terr
	}
	video, verr := q.GetVideoByID(ctx, job.VideoID)
	if verr != nil {
		if errors.Is(verr, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: video missing")
		}
		return verr
	}
	var spoken float64
	if video != nil && video.DurationSeconds != nil {
		spoken = float64(*video.DurationSeconds)
	}
	if err := speechToneTranscriptReadiness(spoken, tr); err != nil {
		return err
	}
	sentiment := runtimecfg.String(ctx, "textcls.sentiment_model")
	toxicity := runtimecfg.String(ctx, "textcls.toxicity_model")
	models, err := c.Models(ctx)
	if err != nil {
		return textclsWaiting(err)
	}
	if !textcls.ModelsReady(models.Models, sentiment, toxicity) {
		return fmt.Errorf("%w: textcls models not installed", mlcore.ErrWaitingModel)
	}
	digest := textcls.DigestForSettings(sentiment, toxicity, models.Models)

	windows, err := textcls.ListContextWindowsForSpeechTone(ctx, dbc.Pool, job.VideoID)
	if err != nil && !strings.Contains(err.Error(), "does not exist") {
		return err
	}
	if len(windows) == 0 {
		windows, err = speechWindowsFromCues(ctx, q, job.VideoID)
		if err != nil {
			return err
		}
	}
	if len(windows) == 0 {
		return nil
	}
	for i := 0; i < len(windows); i += textcls.MaxBatch {
		end := i + textcls.MaxBatch
		if end > len(windows) {
			end = len(windows)
		}
		batch := windows[i:end]
		items := make([]textcls.Item, 0, len(batch))
		for j, w := range batch {
			items = append(items, textcls.Item{ID: fmt.Sprintf("%d", i+j), Text: w.Text})
		}
		scored, err := c.Classify(ctx, items, sentiment, toxicity)
		if err != nil {
			return textclsWaiting(err)
		}
		for j, item := range scored {
			w := batch[j]
			if err := textcls.UpsertSpeechScore(ctx, dbc.Pool, job.VideoID, w.SetID, w.StartTS, w.EndTS, digest, item.Sentiment, item.Toxicity, textcls.LabelsJSON(item.Labels)); err != nil {
				return err
			}
		}
	}
	return nil
}

func speechToneTranscriptReadiness(duration float64, tr *db.VideoTranscript) error {
	if duration <= 0 || tr == nil {
		return fmt.Errorf("waiting_assets: transcript duration unavailable")
	}
	if !transcription.TranscriptFinished(duration, tr.Coverage, tr.Cues) {
		// Transcript generation is still making progress. Yield this claim so
		// the transcript can finish without spending the job's retry budget.
		return &yieldNote{text: "yielded to transcript completion", retrySeconds: 120}
	}
	return nil
}

func textclsWaiting(err error) error {
	return fmt.Errorf("%w: textcls runtime is down: %w", mlcore.ErrWaitingModel, err)
}

func ensureTextclsModels(ctx context.Context) {
	python := filepath.Join(envOr("RUNTIME_DIR", defaultRuntimeDir), "textcls", "bin", "python")
	if _, err := os.Stat(python); err != nil {
		return
	}
	script := filepath.Join(envOr("TEXTCLS_APP_DIR", "/opt/textcls"), "models.py")
	for _, name := range []string{textcls.DefaultSentimentModel, textcls.DefaultToxicityModel} {
		if textclsManifestPresent(name) {
			continue
		}
		slog.Info("installing textcls model", "model", name)
		installCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		cmd := exec.CommandContext(installCtx, python, script, name)
		cmd.Dir = filepath.Dir(script)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		err := cmd.Run()
		cancel()
		if err != nil {
			slog.Warn("textcls model install", "model", name, "error", err)
		}
	}
}

func textclsManifestPresent(name string) bool {
	path := filepath.Join(envOr("TEXTCLS_MODEL_DIR", "/models/textcls"), name, "manifest.json")
	st, err := os.Stat(path)
	return err == nil && st.Size() > 0
}

func speechWindowsFromCues(ctx context.Context, q *db.Queries, videoID pgtype.UUID) ([]textcls.SpeechWindow, error) {
	cues, _, err := loadTranscriptCues(ctx, q, videoID)
	if err != nil {
		return nil, fmt.Errorf("waiting_assets: %w", err)
	}
	zones, err := deadzone.Spans(ctx, q, videoID)
	if err != nil {
		return nil, err
	}
	if len(zones) > 0 {
		kept := cues[:0:0]
		for _, cue := range cues {
			if deadzone.PointInside(cue.Start, zones) {
				continue
			}
			kept = append(kept, cue)
		}
		cues = kept
	}
	if len(cues) == 0 {
		return nil, nil
	}
	const span = 60.0
	var out []textcls.SpeechWindow
	var buf []string
	start := cues[0].Start
	end := cues[0].End
	flush := func() {
		if len(buf) == 0 {
			return
		}
		out = append(out, textcls.SpeechWindow{
			StartTS: start,
			EndTS:   end,
			Text:    strings.Join(buf, " "),
		})
		buf = nil
	}
	for _, cue := range cues {
		if len(buf) > 0 && cue.Start-start >= span {
			flush()
		}
		if len(buf) == 0 {
			start = cue.Start
			end = cue.End
		}
		buf = append(buf, strings.TrimSpace(cue.Text))
		if cue.End > end {
			end = cue.End
		}
	}
	flush()
	return out, nil
}
