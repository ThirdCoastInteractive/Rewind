package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

var diarizeInstallMu sync.Mutex
var diarizeRuntimeMu sync.Mutex
var diarizeProcessStarted bool
var diarizeProcess *os.Process
var diarizeProcessExited = make(chan struct{}, 1)

const (
	diarizeRestartWindow = 10 * time.Minute
	diarizeRestartLimit  = 3
)

// startDiarize brings the sidecar up only when diarize.model is nemotron-3.
// The default stays off, so a normal boot does not install Torch.
// A later exit restarts the sidecar. The old one-shot Wait left :3005 refused
// for the rest of the process lifetime.
func startDiarize(ctx context.Context) {
	go superviseDiarize(ctx)
}

func superviseDiarize(ctx context.Context) {
	backoff := 5 * time.Second
	wasEnabled := true
	restartWindowStart := time.Time{}
	restartCount := 0
	for ctx.Err() == nil {
		enabled := diarizeEnabled(ctx)
		if enabled != wasEnabled {
			if !enabled {
				slog.Info("diarize disabled", "model", runtimecfg.String(ctx, "diarize.model"))
			}
			wasEnabled = enabled
		}
		if !enabled {
			if !sleepCtx(ctx, 30*time.Second) {
				return
			}
			continue
		}
		dir := envOr("RUNTIME_DIR", defaultRuntimeDir)
		device := runtimecfg.String(ctx, "diarize.device")
		if err := ensureDiarize(ctx, dir, device); err != nil {
			slog.Warn("diarize runtime", "error", err)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextRestartDelay(backoff)
			continue
		}
		started := time.Now()
		if !maybeStartDiarize(ctx, device) {
			if !localDiarizeApp() {
				installDiarizeWeights(ctx)
				return
			}
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextRestartDelay(backoff)
			continue
		}
		installDiarizeWeights(ctx)
		select {
		case <-ctx.Done():
			return
		case <-diarizeProcessExited:
			now := time.Now()
			var wait time.Duration
			restartWindowStart, restartCount, wait = diarizeRestartBudget(now, restartWindowStart, restartCount)
			if wait > 0 {
				slog.Error("diarize restart limit reached; waiting before another attempt", "limit", diarizeRestartLimit, "window", diarizeRestartWindow)
				if !sleepCtx(ctx, wait) {
					return
				}
				restartWindowStart = time.Now()
				restartCount = 0
				backoff = 5 * time.Second
			} else {
				slog.Warn("diarize server exited; restarting", "attempt", restartCount, "limit", diarizeRestartLimit)
			}
			if time.Since(started) > 2*time.Minute {
				backoff = 5 * time.Second
			}
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextRestartDelay(backoff)
		}
	}
}

func diarizeRestartBudget(now, windowStart time.Time, count int) (time.Time, int, time.Duration) {
	if windowStart.IsZero() || now.Sub(windowStart) >= diarizeRestartWindow {
		windowStart, count = now, 0
	}
	if count < diarizeRestartLimit {
		return windowStart, count + 1, 0
	}
	return windowStart, count, windowStart.Add(diarizeRestartWindow).Sub(now)
}

func restartPoisonedDiarizeProcess() error {
	if !localHTTPHost(envOr("DIARIZE_URL", "http://127.0.0.1:3005")) {
		return fmt.Errorf("diarize sidecar is remote")
	}
	diarizeRuntimeMu.Lock()
	defer diarizeRuntimeMu.Unlock()
	process := diarizeProcess
	if process == nil {
		return fmt.Errorf("local diarize sidecar is not supervised")
	}
	if err := process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("stop poisoned diarize sidecar: %w", err)
	}
	return nil
}

func localDiarizeApp() bool {
	host := envOr("DIARIZE_URL", "http://127.0.0.1:3005")
	if !localHTTPHost(host) {
		return false
	}
	cwd := envOr("DIARIZE_APP_DIR", "/opt/diarize")
	st, err := os.Stat(cwd)
	return err == nil && st.IsDir()
}

// The sidecar outlives an explicit model operation. Cancellation still
// interrupts a pending runtime install or startup health check.
func startSpeakerOperation(root, ctx context.Context) error {
	c := diarize.FromEnv()
	if c.URL == "" || c.Token == "" {
		return errors.New("speaker model management requires DIARIZE_URL and DIARIZE_TOKEN")
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	err := c.Health(probe)
	cancel()
	if err == nil {
		return nil
	}
	if !localDiarizeApp() {
		return fmt.Errorf("speaker sidecar unavailable: %w", err)
	}
	device := runtimecfg.String(ctx, "diarize.device")
	if err := ensureDiarize(ctx, envOr("RUNTIME_DIR", defaultRuntimeDir), device); err != nil {
		return err
	}
	if !maybeStartDiarize(root, device) {
		return errors.New("speaker runtime could not start")
	}
	wait, end := context.WithTimeout(ctx, 2*time.Minute)
	defer end()
	for {
		if err := c.Health(wait); err == nil {
			return nil
		}
		select {
		case <-wait.Done():
			return fmt.Errorf("speaker runtime startup: %w", wait.Err())
		case <-time.After(time.Second):
		}
	}
}

func ensureAndStartDiarize(ctx context.Context, dir, device string) error {
	if err := ensureDiarize(ctx, dir, device); err != nil {
		return err
	}
	maybeStartDiarize(ctx, device)
	return nil
}

func ensureVoiceSidecar(ctx context.Context) error {
	c := diarize.FromEnv()
	if c.URL == "" {
		return fmt.Errorf("%w: DIARIZE_URL is not configured", mlcore.ErrWaitingModel)
	}
	if model, err := c.VoiceModel(ctx); err == nil && model.Ready && model.Fingerprint != "" {
		return nil
	}
	if !localHTTPHost(c.URL) {
		return fmt.Errorf("%w: remote voice model is unavailable", mlcore.ErrWaitingModel)
	}
	device := runtimecfg.String(ctx, "diarize.device")
	if err := ensureAndStartDiarize(ctx, envOr("RUNTIME_DIR", defaultRuntimeDir), device); err != nil {
		return fmt.Errorf("%w: %v", mlcore.ErrWaitingModel, err)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if model, err := c.VoiceModel(ctx); err == nil {
			if model.Ready && model.Fingerprint != "" {
				return nil
			}
			return fmt.Errorf("%w: %s", mlcore.ErrWaitingModel, model.Error)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: voice sidecar did not become ready", mlcore.ErrWaitingModel)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func maybeStartDiarize(ctx context.Context, device string) bool {
	host := envOr("DIARIZE_URL", "http://127.0.0.1:3005")
	if !localHTTPHost(host) {
		slog.Info("DIARIZE_URL is remote; not starting in-process diarize server", "url", host)
		return false
	}
	cwd := envOr("DIARIZE_APP_DIR", "/opt/diarize")
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		slog.Info("diarize app dir missing; using DIARIZE_URL only", "dir", cwd)
		return false
	}
	diarizeRuntimeMu.Lock()
	defer diarizeRuntimeMu.Unlock()
	if diarizeProcessStarted {
		return true
	}
	args := []string{"app:app", "--host", "0.0.0.0", "--port", "3005", "--workers", "1"}
	python := filepath.Join(envOr("RUNTIME_DIR", defaultRuntimeDir), "diarize", "bin", "python")
	var cmd *exec.Cmd
	if _, err := os.Stat(python); err == nil {
		cmd = exec.CommandContext(ctx, python, append([]string{"-m", "uvicorn"}, args...)...)
	} else if _, err := exec.LookPath("python3"); err == nil {
		cmd = exec.CommandContext(ctx, "python3", append([]string{"-m", "uvicorn"}, args...)...)
	} else {
		slog.Info("diarize python not available; using DIARIZE_URL only")
		return false
	}
	cmd.Dir = cwd
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "DIARIZE_DEVICE=") {
			continue
		}
		env = append(env, entry)
	}
	cmd.Env = envWithAudioRoot(append(env, "DIARIZE_DEVICE="+device), "DIARIZE_AUDIO_ROOT")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		slog.Warn("diarize server not started", "error", err)
		return false
	}
	diarizeProcessStarted = true
	diarizeProcess = cmd.Process
	slog.Info("diarize server started", "cwd", cwd, "listen", host, "device", device)
	go func() {
		err := cmd.Wait()
		if err != nil && ctx.Err() == nil {
			slog.Error("diarize server exited", "error", err)
		}
		diarizeRuntimeMu.Lock()
		if diarizeProcess == cmd.Process {
			diarizeProcess = nil
			diarizeProcessStarted = false
		}
		diarizeRuntimeMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		select {
		case diarizeProcessExited <- struct{}{}:
		default:
		}
	}()
	return true
}

func installDiarizeWeights(ctx context.Context) {
	c := diarize.FromEnv()
	if c.URL == "" {
		return
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		if ctx.Err() != nil {
			return
		}
		if err := c.Health(ctx); err == nil {
			break
		}
		if time.Now().After(deadline) {
			slog.Warn("diarize sidecar did not become healthy; weights were not installed")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
	models, err := c.Models(ctx)
	if err != nil {
		slog.Warn("diarize models", "error", err)
		return
	}
	if _, ok := diarize.Ready(models.Models, diarize.ModelNemotron3); ok {
		return
	}
	slog.Info("installing nemotron-3 weights")
	installCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	if err := c.Install(installCtx, diarize.ModelNemotron3); err != nil {
		slog.Warn("diarize install", "error", err)
	}
}

func diarizeEnabled(ctx context.Context) bool {
	return diarize.Enabled(ctx)
}

func maybeEnqueueDiarize(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID) error {
	if !diarizeEnabled(ctx) {
		return nil
	}
	q := dbc.Queries(ctx)
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		return err
	}
	if video.IngestOpen {
		if video.PlayableThrough == nil || video.VideoPath == nil {
			return nil
		}
		return diarize.EnqueueLive(ctx, q, videoID, *video.VideoPath, *video.PlayableThrough)
	}
	path, cleanup := resolveVideoPath(ctx, video, envOr("DOWNLOADS_DIR", "/downloads"))
	if cleanup != nil {
		defer cleanup()
	}
	return diarize.EnqueueIfMissing(ctx, q, videoID, path)
}

func diarizeDigest(ctx context.Context) string {
	return diarize.Digest(ctx)
}

func enqueueDiarizeBackfill(ctx context.Context, dbc *db.DatabaseConnection) error {
	if runtimecfg.Bool(ctx, "ml.paused") {
		return nil
	}
	if !diarizeEnabled(ctx) || runtimecfg.String(ctx, "diarize.backfill") != "true" {
		return nil
	}
	c := diarize.FromEnv()
	if c.URL == "" {
		return nil
	}
	models, err := c.Models(ctx)
	if err != nil {
		return nil
	}
	fingerprint, ok := diarize.Ready(models.Models, diarize.ModelNemotron3)
	if !ok {
		return nil
	}
	q := dbc.Queries(ctx)
	videos, err := q.ListVideosNeedingDiarize(ctx, &db.ListVideosNeedingDiarizeParams{
		Fingerprint: fingerprint,
		RowLimit:    50,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	for _, videoID := range videos {
		if err := maybeEnqueueDiarize(ctx, dbc, videoID); err != nil {
			return err
		}
	}
	return nil
}

func handleDiarize(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, downloadsDir string) error {
	if !diarizeEnabled(ctx) {
		return nil
	}
	q := dbc.Queries(ctx)
	video, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: video not found")
		}
		return err
	}
	if video.IngestOpen != (job.PromptVersion == diarize.LivePrompt) {
		return mlcore.ErrSuperseded
	}
	videoPath, cleanup := resolveVideoPath(ctx, video, downloadsDir)
	if cleanup != nil {
		defer cleanup()
	}
	if videoPath == "" {
		return fmt.Errorf("waiting_assets: no video file")
	}
	if video.IngestOpen {
		return handleLiveDiarize(ctx, dbc, job, video, videoPath)
	}
	mediaFP, err := audioevents.FingerprintFile(videoPath)
	if err != nil {
		mediaFP = mediaSourceFingerprint(ctx, video)
	}
	if job.InputHash != "" && strings.SplitN(job.InputHash, ":", 2)[0] != mediaFP {
		return mlcore.ErrSuperseded
	}
	excluded, analysisFP, err := diarize.LoadRegions(ctx, q, job.VideoID, mediaFP)
	if err != nil {
		return err
	}
	if parts := strings.SplitN(job.InputHash, ":", 2); len(parts) == 2 && parts[1] != analysisFP {
		return mlcore.ErrSuperseded
	}
	c := diarize.FromEnv()
	if c.URL == "" {
		return fmt.Errorf("%w: DIARIZE_URL is not configured", mlcore.ErrWaitingModel)
	}
	models, err := c.Models(ctx)
	if err != nil {
		return fmt.Errorf("%w: %v", mlcore.ErrWaitingModel, err)
	}
	fingerprint, ok := diarize.Ready(models.Models, diarize.ModelNemotron3)
	if !ok {
		return fmt.Errorf("%w: nemotron-3 is not installed", mlcore.ErrWaitingModel)
	}
	if video.DurationSeconds != nil && *video.DurationSeconds > 0 && diarizeMaxSpeakers(job) == diarize.MaxSpeakers {
		state, err := diarize.LoadLive(ctx, q, job.VideoID)
		if err != nil {
			return err
		}
		if state.Archive == mediaFP && mediaFP != "" && len(state.Coverage) > 0 {
			prev, err := q.GetSpeakerTurns(ctx, job.VideoID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if prev != nil && prev.SourceFingerprint == state.Source && prev.Fingerprint == fingerprint && prev.AnalysisFingerprint == diarize.LivePrompt && reusableLiveSpeakers(prev.Turns) {
				return finishLiveSpeakers(ctx, dbc, job, downloadsDir, videoPath, float64(*video.DurationSeconds), fingerprint, analysisFP, state)
			}
		}
	}
	device := runtimecfg.String(ctx, "diarize.device")
	if !strings.EqualFold(device, "cpu") {
		// The full-file wav comes next. Refuse it while the card is short.
		if err := admitModel(ctx, "nemotron"); err != nil {
			return err
		}
	}
	wavPath, err := cachedFullWav16k(ctx, videoPath)
	if err != nil {
		if errors.Is(err, errNoAudio) {
			return publishSpeakerTurns(ctx, dbc, job, downloadsDir, fingerprint, mediaFP, nil, analysisFP)
		}
		return err
	}
	if !strings.EqualFold(device, "cpu") {
		if err := admitModel(ctx, "nemotron"); err != nil {
			return err
		}
	}
	turns, gotFP, err := c.DiarizeRegions(ctx, wavPath, diarize.ModelNemotron3, device, diarizeMaxSpeakers(job), excluded)
	if err != nil {
		return handleDiarizeError(c, err)
	}
	if gotFP != "" {
		fingerprint = gotFP
	}
	return publishSpeakerTurns(ctx, dbc, job, downloadsDir, fingerprint, mediaFP, turns, analysisFP)
}

func handleDiarizeError(c *diarize.Client, err error) error {
	if isPoisonedDiarizeCUDAError(err) {
		if !localHTTPHost(c.URL) {
			return fmt.Errorf("%w: remote diarize sidecar CUDA context is poisoned; restart the sidecar", mlcore.ErrWaitingModel)
		}
		if restartErr := restartPoisonedDiarizeProcess(); restartErr != nil {
			return fmt.Errorf("%w: CUDA context poisoned; local sidecar restart failed: %v", mlcore.ErrInfrastructure, restartErr)
		}
		return fmt.Errorf("%w: CUDA context poisoned; local sidecar restart requested", mlcore.ErrInfrastructure)
	}
	return diarizeSidecarError(err)
}

func isPoisonedDiarizeCUDAError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "cuda_context_poisoned") ||
		(strings.Contains(message, "cuda") && (strings.Contains(message, "sticky error detected") ||
			strings.Contains(message, "custreamiscapturing") || strings.Contains(message, "cuda unknown") ||
			strings.Contains(message, "cuda error: unknown error")))
}

// diarizeSidecarError classifies a failed /v1/diarize call.
// A waiting_model response stays a model wait. A dropped connection is queued
// again and is not a job failure.
func diarizeSidecarError(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "waiting_model") {
		return fmt.Errorf("%w: %v", mlcore.ErrWaitingModel, err)
	}
	if transportLost(err) {
		return fmt.Errorf("%w: %v", mlcore.ErrInfrastructure, err)
	}
	return err
}

// transportLost is a dropped connection. The job is queued again and is not a failure.
func transportLost(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "EOF") || strings.Contains(msg, "connection reset") || strings.Contains(msg, "broken pipe")
}

// diarizeMaxSpeakers reads ";max_speakers=N" from the job prompt. A missing suffix is 20.
func diarizeMaxSpeakers(job *db.MlJob) int {
	if job == nil {
		return diarize.MaxSpeakers
	}
	return diarize.MaxSpeakersFromPrompt(job.PromptVersion)
}

func publishSpeakerTurns(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, downloadsDir, modelFingerprint, sourceFingerprint string, turns []diarize.Turn, analysisFingerprint ...string) error {
	if turns == nil {
		turns = []diarize.Turn{}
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
	v, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		return err
	}
	path, cleanup := resolveVideoPath(ctx, v, downloadsDir)
	if cleanup != nil {
		defer cleanup()
	}
	currentFP := mediaSourceFingerprint(ctx, v)
	if path != "" {
		if fp, e := audioevents.FingerprintFile(path); e == nil {
			currentFP = fp
		}
	}
	if currentFP != sourceFingerprint {
		return mlcore.ErrSuperseded
	}
	wantAnalysis := ""
	if len(analysisFingerprint) > 0 {
		wantAnalysis = analysisFingerprint[0]
	}
	if wantAnalysis != "" {
		_, currentAnalysis, err := diarize.LoadRegions(ctx, q, job.VideoID, sourceFingerprint)
		if err != nil {
			return err
		}
		if currentAnalysis != wantAnalysis {
			return mlcore.ErrSuperseded
		}
	}
	turns = diarize.ClampTurns(turns, v.DurationSeconds)
	zones, err := deadzone.Spans(ctx, q, job.VideoID)
	if err != nil {
		return err
	}
	prev, prevErr := q.GetSpeakerTurns(ctx, job.VideoID)
	if prevErr != nil && !errors.Is(prevErr, pgx.ErrNoRows) {
		return prevErr
	}
	if len(zones) > 0 {
		clipped := make([]diarize.Turn, 0, len(turns))
		for _, turn := range turns {
			start, end, ok := deadzone.ClipSpan(turn.Start, turn.End, zones)
			if !ok {
				continue
			}
			turn.Start, turn.End = start, end
			clipped = append(clipped, turn)
		}
		turns = clipped
	}
	if turns == nil {
		turns = []diarize.Turn{}
	}
	raw, err := json.Marshal(turns)
	if err != nil {
		return err
	}
	turnSum := sha256.Sum256(raw)
	turnHash := hex.EncodeToString(turnSum[:])
	if err = q.UpsertSpeakerTurns(ctx, &db.UpsertSpeakerTurnsParams{
		VideoID:             job.VideoID,
		Model:               diarize.ModelNemotron3,
		Fingerprint:         modelFingerprint,
		Turns:               raw,
		Source:              "audio",
		SourceFingerprint:   sourceFingerprint,
		TurnHash:            turnHash,
		AnalysisFingerprint: wantAnalysis,
	}); err != nil {
		return err
	}
	if prevErr == nil && prev != nil && prev.TurnHash != turnHash && prev.SourceFingerprint == sourceFingerprint {
		if err = deadzone.RetargetTurnHash(ctx, q, job.VideoID, sourceFingerprint, prev.TurnHash, turnHash, diarizeSpeakerLabels(turns)); err != nil {
			return err
		}
	}
	if err = enqueueEnrichedContext(ctx, q, job.VideoID); err != nil {
		return err
	}
	if err = queueVoiceMatch(ctx, q, job.VideoID, sourceFingerprint, turnHash); err != nil {
		return err
	}
	if err = q.DeleteLiveSpeakerState(ctx, job.VideoID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func diarizeSpeakerLabels(turns []diarize.Turn) []string {
	seen := map[string]bool{}
	var out []string
	for _, turn := range turns {
		if turn.Speaker == "" || seen[turn.Speaker] {
			continue
		}
		seen[turn.Speaker] = true
		out = append(out, turn.Speaker)
	}
	return out
}
