package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/sync/semaphore"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/modelruntime"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// contextLoader serializes the first context claim until Ollama has canaried.
// ClaimMLJob's SlotLimit count races across workers, so SQL alone cannot keep
// a cold start to one loader.
var contextLoader sync.Mutex

// gpuAdmission is the only GPU serializer. Each kind keeps its own worker.
// A waiter must be able to exit when shutdown or lease loss cancels its job.
var gpuAdmission = semaphore.NewWeighted(1)

// yieldNote is a checkpoint yield that names who took the GPU.
// It unwraps to vision.ErrYield, so the job is requeued and not counted as a failure.
type yieldNote struct {
	text         string
	retrySeconds int32
}

func (e *yieldNote) Error() string { return e.text }

func (e *yieldNote) Unwrap() error { return vision.ErrYield }

func peerYield(kind, id string, retrySeconds ...int32) error {
	retry := int32(0)
	if len(retrySeconds) > 0 && retrySeconds[0] > 0 {
		retry = retrySeconds[0]
	}
	return &yieldNote{text: "yielded to " + kind + " " + id, retrySeconds: retry}
}

func openCardYield(retrySeconds ...int32) error {
	return &yieldNote{text: "yielded to an open caption or speaker model", retrySeconds: yieldRetry(retrySeconds)}
}

func yieldRetry(retrySeconds []int32) int32 {
	if len(retrySeconds) != 0 && retrySeconds[0] > 0 {
		return retrySeconds[0]
	}
	return 5
}

func yieldBackoff(checkpoint []byte) int32 {
	count := yieldCount(checkpointFields(checkpoint)["yields"])
	switch {
	case count <= 1:
		return 5
	case count == 2:
		return 15
	case count == 3:
		return 60
	default:
		return 300
	}
}

func mlWorker(ctx context.Context, dbc *db.DatabaseConnection, workerID, downloadsDir string, ollama *mlcore.Ollama, wake <-chan struct{}, kinds []string) {
	q := dbc.Queries(ctx)
	// One claimant per kind observes committed leases before filling the next
	// slot. Finishing a job wakes this dispatcher even without a queue insert.
	finished := make(chan struct{})
	active := 0
	var scheduleCheck time.Time
	var maxPriority int32
	var handlers sync.WaitGroup
	defer handlers.Wait()
	for {
		if ctx.Err() != nil {
			return
		}
		if runtimecfg.Bool(ctx, "ml.paused") {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			case <-time.After(30 * time.Second):
			}
			continue
		}
		emptyClaim := false
		for {
			select {
			case <-finished:
				active--
			default:
			}
			whisperDevice := runtimecfg.Env(ctx, "WHISPER_DEVICE")
			diarizeDevice := runtimecfg.String(ctx, "diarize.device")
			slots := claimSlotLimit(kinds, int32(runtimecfg.Int(ctx, "ml.concurrent")), ollama, whisperDevice, diarizeDevice)
			if active >= int(slots) {
				break
			}
			if runtimecfg.Bool(ctx, "ml.paused") {
				emptyClaim = true
				break
			}
			if !transcribeRuntimeReady(ctx, q, kinds) {
				break
			}
			heldLoader := false
			if wantsKind(kinds, "context_windows") && (ollama == nil || !ollama.Resident()) {
				if !contextLoader.TryLock() {
					break
				}
				heldLoader = true
				if ollama != nil && ollama.Resident() {
					contextLoader.Unlock()
					heldLoader = false
				}
			}
			// Claiming while the GPU is busy marks the row processing, and the
			// running job's yield check only sees queued work. Leave it queued.
			if len(kinds) == 1 && gpuKindBusy(kinds[0], whisperDevice, diarizeDevice) {
				if heldLoader {
					contextLoader.Unlock()
					heldLoader = false
				}
				select {
				case <-ctx.Done():
					return
				case <-wake:
				case <-time.After(200 * time.Millisecond):
				}
				continue
			}
			// Keep priority-200+ maintenance work claimable during normal runs.
			// ClaimMLJob gives old background jobs an age bump so continuous fresh
			// arrivals cannot starve the maintenance queue.
			// Sample activity once per dispatch window, not on every attempted claim.
			if plugin.LiveIngest() == nil && time.Now().After(scheduleCheck) {
				maxPriority = 0
				if modelruntime.BackgroundWait(ctx, q) != "" {
					maxPriority = 41
				}
				scheduleCheck = time.Now().Add(2 * time.Second)
			}
			job, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{
				WorkerID:    workerID,
				Kinds:       kinds,
				SlotLimit:   slots,
				MaxPriority: maxPriority,
				MaxAttempts: int32(maxMLAttempts(ctx)),
			})
			if err != nil {
				if heldLoader {
					contextLoader.Unlock()
				}
				if errors.Is(err, pgx.ErrNoRows) {
					emptyClaim = true
				} else {
					slog.Error("claim ml job", "error", err)
				}
				break
			}
			if job == nil {
				if heldLoader {
					contextLoader.Unlock()
				}
				emptyClaim = true
				break
			}
			active++
			handlers.Add(1)
			go func() {
				defer handlers.Done()
				runClaimedMLJob(ctx, dbc, job, downloadsDir, ollama, heldLoader)
				select {
				case finished <- struct{}{}:
				case <-ctx.Done():
				}
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-finished:
			active--
		case <-time.After(idleClaimWait(emptyClaim)):
		}
	}
}

func runClaimedMLJob(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, downloadsDir string, ollama *mlcore.Ollama, heldLoader bool) {
	err := processMLJob(ctx, dbc, job, downloadsDir, ollama)
	if heldLoader {
		contextLoader.Unlock()
	}
	var named *yieldNote
	if errors.As(err, &named) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	q := dbc.Queries(ctx)
	if shouldCooldownRuntime(err) {
		// A cold context-model load can take minutes; cooling the whole kind parks thousands of jobs.
		if job.Kind != "context_windows" || ollama.Resident() {
			for _, kind := range runtimeCooldownKinds(job.Kind) {
				coolDownKind(ctx, q, kind, err.Error())
			}
		}
	} else if err == nil {
		if e := q.RecordMLRuntimeSuccess(ctx, job.Kind); e != nil {
			slog.Error("record runtime recovery", "error", e)
		}
	}
}

func mlJobSkipsOllama(kind string) bool {
	switch kind {
	case "context_windows", "visual_index", "face_index", "refine_boundaries", "comment_classify", "speech_tone", "diarize", "voice_match", "audio_events", "clip_judgment", "align_words", "image_gen":
		return true
	default:
		return false
	}
}

func idleClaimWait(emptyClaim bool) time.Duration {
	if emptyClaim {
		return 30 * time.Second
	}
	return 3 * time.Second
}

func processMLJob(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, downloadsDir string, ollama *mlcore.Ollama) error {
	jobCtx, captureErr := runtimecfg.Job(ctx, dbc, "ml", job.ID)
	if captureErr != nil {
		// The claim already owns a lease even if capturing its settings failed.
		return finishMLJob(ctx, dbc.Queries(ctx), job, fmt.Errorf("capture ML job settings: %w", captureErr))
	}
	ctx = jobCtx
	var jobErr error
	ctx, endJob := observability.Start(ctx, "job.ml",
		attribute.String("job.kind", "ml"),
		attribute.String("ml.kind", job.Kind),
		attribute.String("job.id", uuidString(job.ID)),
		attribute.String("job.video_id", uuidString(job.VideoID)),
	)
	defer func() {
		if jobErr == nil || errors.Is(jobErr, context.Canceled) || errors.Is(jobErr, vision.ErrYield) || errors.Is(jobErr, mlcore.ErrSuperseded) {
			endJob(nil)
			return
		}
		endJob(jobErr)
	}()
	if job.VoiceCampaignTargetID.Valid {
		ctx = voiceCampaignContext(ctx)
	}
	primary := runtimecfg.String(ctx, "ml.context_model")
	challengers := splitCSV(runtimecfg.String(ctx, "ml.challengers"))
	ollama = ollama.ForJob(primary)
	q := dbc.Queries(ctx)
	slog.Info("ml job claimed", "id", uuidString(job.ID), "kind", job.Kind, "video_id", uuidString(job.VideoID), "attempts", job.Attempts)
	hctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go heartbeatML(hctx, q, job, cancel)

	var err error
	model := primary
	switch job.Kind {
	case "transcribe":
		model = runtimecfg.String(ctx, "whisper.model")
	case "visual_index":
		model = runtimecfg.String(ctx, "vision.clip_model")
	case "face_index":
		model = vision.FaceModel
	case "comment_classify", "speech_tone":
		model = runtimecfg.String(ctx, "textcls.sentiment_model")
	case "diarize":
		model = runtimecfg.String(ctx, "diarize.model")
	case "voice_match":
		model = "resemblyzer"
	case "audio_events":
		model = runtimecfg.String(ctx, "audio_events.model")
	case "clip_judgment":
		model = runtimecfg.String(ctx, "clip_judgment.model")
		if model == "" {
			model = primary
		}
	}
	if job.Kind == "transcribe" {
		err = probeWhisperCLI(hctx, loadWhisperConfig(hctx))
	}
	if err == nil {
		var release func()
		var leaseErr error
		if mlJobSkipsOllama(job.Kind) {
			release = func() {}
		} else {
			release, leaseErr = modelruntime.Acquire(hctx, model)
		}
		if leaseErr != nil {
			err = fmt.Errorf("waiting_model: waiting_capacity")
		} else {
			defer release()
			// Admission covers the handler only. FinishMLJob runs after it returns.
			if job.Kind == "visual_index" {
				// Visual index does not start and does not take the GPU lock.
				err = nil
			} else {
				err = withGPUAdmission(hctx, job.Kind, func() error {
					switch job.Kind {
					case plugin.KindTranscribe:
						return handleTranscribe(hctx, dbc, job, downloadsDir)
					case plugin.KindAlignWords:
						return handleAlignWords(hctx, dbc, job)
					case plugin.KindFaceIndex:
						return handleFaceVision(hctx, dbc, job)
					case plugin.KindContext:
						if err := releaseUnfinishedContext(hctx, q, job); err != nil {
							return err
						}
						if err := admitContextOrYield(hctx, q, job, ollama); err != nil {
							return err
						}
						return handleContextWindows(hctx, dbc, job, ollama, primary, challengers)
					case plugin.KindRefine:
						return handleRefineBoundaries(hctx, dbc, job)
					case plugin.KindClassify:
						return handleCommentClassify(hctx, dbc, job)
					case plugin.KindSpeechTone:
						return handleSpeechTone(hctx, dbc, job)
					case plugin.KindDiarize:
						return handleDiarize(hctx, dbc, job, downloadsDir)
					case plugin.KindVoiceMatch:
						return handleVoiceMatch(hctx, dbc, job, downloadsDir)
					case plugin.KindAudioEvents:
						return handleAudioEvents(hctx, dbc, job, downloadsDir)
					case plugin.KindClipJudgment:
						if err := releaseStaleClipJudgment(hctx, q, job); err != nil {
							return err
						}
						if err := yieldClipJudgmentToPeer(hctx, q, job); err != nil {
							return err
						}
						if err := admitContextOrYield(hctx, q, job, ollama); err != nil {
							return err
						}
						return handleClipJudgment(hctx, dbc, job, ollama)
					case plugin.KindImageGen:
						return handleImageGen(hctx, dbc, job, ollama)
					default:
						return fmt.Errorf("unknown ml job kind %q", job.Kind)
					}
				})
			}
		}
	}
	if hctx.Err() == nil && transcription.IsExportPassageRepair(job) && (err == nil || errors.Is(err, errTranscriptRepairRejected)) {
		warmHeldTimings(hctx, q, job)
	}
	if err != nil && hctx.Err() != nil {
		// Lease fencing or shutdown can cancel a request that otherwise looked
		// like a model outage. Keep that cancellation from cooling the kind.
		err = hctx.Err()
	}
	cancel()
	finErr := finishMLJob(ctx, q, job, err)
	if job.Kind == plugin.KindDiarize && (finErr == nil || errors.Is(finErr, mlcore.ErrSuperseded)) {
		resumeLiveDiarize(ctx, dbc, job, finErr)
	}
	if err != nil {
		jobErr = err
	} else {
		jobErr = finErr
	}
	return finErr
}

func finishMLJob(ctx context.Context, q *db.Queries, job *db.MlJob, err error) error {
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	// Shutdown cancels the parent context. Finish only the claim we still own,
	// with a bounded cleanup context that retains its captured configuration.
	timeout := 5 * time.Second
	if job.Kind == plugin.KindAlignWords && err != nil {
		// Fallback may need to fingerprint a long transcript for several held exports.
		timeout = 30 * time.Second
	}
	ctx, cleanup := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cleanup()

	// Cancellation and global pause revoke the lease before the handler exits.
	// Do not report completion or schedule completion notifications for that run.
	if active, leaseErr := q.MLJobLeaseActive(ctx, job.ID, job.LeaseToken); leaseErr != nil {
		return leaseErr
	} else if !active {
		return context.Canceled
	}
	status, lastErr, retrySeconds := mlJobOutcome(err, job.FailureCount)
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, mlcore.ErrSuperseded) {
		if transportLost(err) {
			transportFailures, terr := q.RecordMLJobTransportFailure(ctx, &db.RecordMLJobTransportFailureParams{ID: job.ID, LeaseToken: job.LeaseToken})
			if terr != nil {
				slog.Warn("record ml transport failure", "id", uuidString(job.ID), "error", terr)
			} else {
				status, lastErr, retrySeconds = transportLossOutcome(transportFailures, err)
			}
		} else if rerr := q.ResetMLJobTransportFailures(ctx, &db.ResetMLJobTransportFailuresParams{ID: job.ID, LeaseToken: job.LeaseToken}); rerr != nil {
			slog.Warn("reset ml transport failures", "id", uuidString(job.ID), "error", rerr)
		}
	}
	if shouldCapMLJob(job, err, status, runtimecfg.Int(ctx, "ml.max_attempts")) {
		status = "failed"
		lastErr = "attempt cap: " + strings.TrimSpace(lastErr)
		if lastErr == "attempt cap:" {
			lastErr = "attempt cap: job exceeded its retry budget"
		}
		retrySeconds = 0
	}
	if row, gerr := q.GetMLJob(ctx, job.ID); gerr == nil && row != nil && row.LastError == "pause requested" {
		switch status {
		case "queued", "retry_wait", "waiting_model", "waiting_assets":
			status = "paused"
			lastErr = ""
			retrySeconds = 0
		}
	}
	switch status {
	case "succeeded":
		slog.Info("ml job succeeded", "id", uuidString(job.ID), "kind", job.Kind)
	case "superseded":
		slog.Info("ml job superseded", "id", uuidString(job.ID), "kind", job.Kind)
	case "waiting_model", "waiting_assets":
		slog.Warn("ml job "+status, "id", uuidString(job.ID), "kind", job.Kind, "error", err)
	case "failed", "retry_wait":
		slog.Error("ml job failed", "id", uuidString(job.ID), "kind", job.Kind, "error", err)
	}
	if changed, ferr := finishOwnedJobWithDependents(ctx, q, job, &db.FinishMLJobParams{
		ID:            job.ID,
		Status:        status,
		LastError:     lastErr,
		ModelDigest:   "",
		PromptVersion: "",
		LeaseToken:    job.LeaseToken,
		RetrySeconds:  retrySeconds,
	}); ferr != nil {
		slog.Error("finish ml job", "id", uuidString(job.ID), "error", ferr)
		return ferr
	} else if changed == 0 {
		return context.Canceled
	} else if oerr := clipready.ObserveFinished(ctx, q, clipready.FinishedJob{
		ID:      job.ID,
		VideoID: job.VideoID,
		Kind:    job.Kind,
		Status:  status,
		Error:   lastErr,
		Attempt: job.Attempts,
	}); oerr != nil {
		slog.Warn("clip event", "id", uuidString(job.ID), "error", oerr)
	}
	return err
}

func transportLossOutcome(consecutive int32, err error) (status, lastError string, retrySeconds int32) {
	if consecutive < 1 {
		consecutive = 1
	}
	delays := []int32{120, 600, 1800}
	index := int(consecutive - 1)
	if index >= len(delays) {
		index = len(delays) - 1
	}
	status = "queued"
	if consecutive >= 3 {
		status = "waiting_model"
	}
	return status, err.Error(), delays[index]
}

func maxMLAttempts(ctx context.Context) int {
	if maxAttempts := runtimecfg.Int(ctx, "ml.max_attempts"); maxAttempts > 0 {
		return maxAttempts
	}
	return 50
}

func shouldCapMLJob(job *db.MlJob, err error, status string, maxAttempts int) bool {
	if job == nil || err == nil || errors.Is(err, context.Canceled) || errors.Is(err, mlcore.ErrSuperseded) || errors.Is(err, vision.ErrYield) || isResourceWaitErr(err) {
		return false
	}
	if maxAttempts < 1 {
		maxAttempts = 50
	}
	if int(job.AttemptCapCount) < maxAttempts {
		return false
	}
	switch status {
	case "queued", "retry_wait", "waiting_model", "waiting_assets":
		return true
	default:
		return false
	}
}

func isResourceWaitErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "free VRAM is below") || strings.Contains(msg, "waiting_capacity")
}

func runtimeCooldownKinds(kind string) []string {
	if kind == "comment_classify" || kind == "speech_tone" {
		return []string{"comment_classify", "speech_tone"}
	}
	return []string{kind}
}

func shouldCooldownRuntime(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, mlcore.ErrSuperseded) || errors.Is(err, vision.ErrYield) {
		return false
	}
	// A dropped sidecar connection is one job's transport error. It does not park the kind.
	if transportLost(err) {
		return false
	}
	if strings.Contains(err.Error(), "waiting_assets") || strings.Contains(err.Error(), "waiting_capacity") {
		return false
	}
	// A full card retries the span. It does not park the kind.
	// Image generation has no measured megabyte budget. wait_reason=vram is the same stop.
	// An empty CUDA pool is the same kind of wait: the next reconcile starts a server
	// once free memory clears the reserve. A 15-minute kind cooldown would sit on that.
	if strings.Contains(err.Error(), "free VRAM is below") || strings.Contains(err.Error(), "wait_reason=vram") || strings.Contains(err.Error(), "whisper pool is down") {
		return false
	}
	return errors.Is(err, mlcore.ErrInfrastructure) || mlcore.IsWaiting(err)
}

// admitContextOrYield leaves the card for an open caption span or speaker model.
func admitContextOrYield(ctx context.Context, q *db.Queries, job *db.MlJob, ollama *mlcore.Ollama) error {
	yield, err := yieldForOpenCard(ctx, q, ollama)
	if err != nil {
		return err
	}
	if yield {
		if err := bumpMLJobYields(ctx, q, job); err != nil {
			return err
		}
		return openCardYield(yieldBackoff(job.Checkpoint))
	}
	return admitContextModel(ctx, ollama)
}

func mlJobOutcome(err error, failureCount int32) (status, lastErr string, retrySeconds int32) {
	switch {
	case err == nil:
		return "succeeded", "", 0
	case errors.Is(err, errNoAudio):
		return "succeeded", err.Error(), 0
	case errors.Is(err, vision.ErrYield):
		// Checkpointed work yields to the scheduler without counting as a failure.
		// A short delay prevents reclaiming the same job in a tight loop.
		// Caption-slice yields keep an empty last_error. Peer and open-card yields name who they waited for.
		note := ""
		var named *yieldNote
		if errors.As(err, &named) && named != nil {
			note = named.Error()
			return "queued", note, named.retrySeconds
		}
		return "queued", note, 5
	case errors.Is(err, context.Canceled):
		return "queued", "", 5
	case errors.Is(err, mlcore.ErrSuperseded):
		return "superseded", err.Error(), 0
	case errors.Is(err, errTextclsExhausted):
		return "failed", err.Error(), 0
	case errors.Is(err, errTranscriptRepairRejected), errors.Is(err, errTimingReview):
		return "failed", err.Error(), 0
	case errors.Is(err, transcription.ErrCoverageLow):
		// Low coverage is terminal. A retry would claim the same job id.
		return "failed", transcription.ErrCoverageLow.Error(), 0
	case errors.Is(err, errIncompleteMaster):
		return "failed", err.Error(), 0
	case err != nil && strings.Contains(err.Error(), "invalid provider judgment"):
		// The same answer fails the same way on every retry. Saved chunks stay.
		return "failed", err.Error(), 0
	case isResourceWaitErr(err):
		// Transient VRAM or concurrency pressure is not a job failure. Requeue
		// with a short delay so jobs resume as soon as capacity opens up.
		return "queued", err.Error(), 30
	case err != nil && strings.Contains(err.Error(), "waiting_assets"):
		return waitBudget("waiting_assets", err, failureCount)
	case transportLost(err):
		// The sidecar connection dropped. Queue the same job again. This is not a failure.
		return "queued", err.Error(), 120
	case errors.Is(err, mlcore.ErrInfrastructure):
		return waitBudget("waiting_model", err, failureCount)
	case mlcore.IsWaiting(err):
		return waitBudget("waiting_model", err, failureCount)
	default:
		if failureCount < 3 {
			return "retry_wait", err.Error(), []int32{60, 300, 900}[failureCount]
		}
		return "failed", err.Error(), 0
	}
}

func waitBudget(status string, err error, failureCount int32) (string, string, int32) {
	if failureCount < 4 {
		return status, err.Error(), []int32{120, 600, 1800, 7200}[failureCount]
	}
	return "failed", err.Error(), 0
}

func claimSlotLimit(kinds []string, concurrent int32, ollama *mlcore.Ollama, whisperDevice, diarizeDevice string) int32 {
	_ = ollama
	if concurrent < 1 {
		concurrent = 4
	}
	// The alignment sidecar serializes inference. Each job already overlaps
	// two audio extractions. Leave room for an interactive repair without
	// letting an archive backlog consume every CPU slot.
	if len(kinds) == 1 && kinds[0] == plugin.KindAlignWords {
		return min(concurrent, 2)
	}
	// Slot caps are per kind. Several kinds in one slice are not a reason to
	// return 1; only a single GPU kind is capped at one claim.
	if len(kinds) == 1 && kindUsesGPU(kinds[0], whisperDevice, diarizeDevice) {
		return 1
	}
	return concurrent
}

func kindUsesGPU(kind, _, _ string) bool {
	switch kind {
	case "visual_index", "face_index", "context_windows", "clip_judgment", "image_gen":
		return true
	default:
		// Transcribe and diarize stay off the lock for every device, including cuda.
		// image_gen joins the lock. It has no VRAM budget until a plate is measured.
		return false
	}
}

func withGPUAdmission(ctx context.Context, kind string, fn func() error) error {
	if kindUsesGPU(kind, runtimecfg.Env(ctx, "WHISPER_DEVICE"), runtimecfg.String(ctx, "diarize.device")) {
		if err := gpuAdmission.Acquire(ctx, 1); err != nil {
			return err
		}
		defer gpuAdmission.Release(1)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

// gpuKindBusy reports whether this kind would block on GPU admission.
// CPU kinds are never busy here, so their workers keep claiming.
func gpuKindBusy(kind, whisperDevice, diarizeDevice string) bool {
	if !kindUsesGPU(kind, whisperDevice, diarizeDevice) {
		return false
	}
	if gpuAdmission.TryAcquire(1) {
		gpuAdmission.Release(1)
		return false
	}
	return true
}

// gpuJobShouldYield names a runnable peer of another GPU kind.
// The peer must be queued, due now, dependency-ready, not cooled, and a lower
// priority number than this job. A retry_wait row, a blocked dependency, and a
// processing row are not reasons to yield.
func gpuJobShouldYield(ctx context.Context, q *db.Queries, self string, priority int32) (kind, id string, yield bool, err error) {
	others := otherGPUKinds(ctx, self)
	if q == nil || len(others) == 0 {
		return "", "", false, nil
	}
	peerID, peerKind, ok, err := db.HigherPriorityMLPeer(ctx, q, others, priority)
	if err != nil || !ok {
		return "", "", false, err
	}
	return peerKind, peerID, true, nil
}

type yieldCheckpointStore interface {
	GetMLJob(context.Context, pgtype.UUID) (*db.MlJob, error)
	UpdateMLJobProgress(context.Context, *db.UpdateMLJobProgressParams) (int64, error)
}

func bumpMLJobYields(ctx context.Context, q *db.Queries, job *db.MlJob) error {
	if q == nil || job == nil {
		return fmt.Errorf("yield checkpoint: missing job")
	}
	return updateMLJobYields(ctx, q, job, false)
}

func resetMLJobYields(ctx context.Context, q *db.Queries, job *db.MlJob) error {
	if q == nil || job == nil {
		return fmt.Errorf("yield checkpoint: missing job")
	}
	return updateMLJobYields(ctx, q, job, true)
}

// Handlers can save newer progress after the claim. Never overwrite it with
// the original checkpoint if the read fails or the lease has changed.
func updateMLJobYields(ctx context.Context, q yieldCheckpointStore, job *db.MlJob, reset bool) error {
	row, err := q.GetMLJob(ctx, job.ID)
	if err != nil {
		return leaseLost(err)
	}
	if row == nil || row.Status != "processing" || !job.LeaseToken.Valid || row.LeaseToken != job.LeaseToken {
		return mlcore.ErrSuperseded
	}
	var raw []byte
	if reset {
		values := checkpointFields(row.Checkpoint)
		values["yields"] = json.RawMessage("0")
		raw, err = json.Marshal(values)
	} else {
		raw, err = mergeYieldCheckpoint(row.Checkpoint, job.Checkpoint)
	}
	if err != nil {
		return err
	}
	changed, err := q.UpdateMLJobProgress(ctx, &db.UpdateMLJobProgressParams{Checkpoint: raw, ID: job.ID, LeaseToken: job.LeaseToken})
	if err != nil {
		return err
	}
	if changed == 0 {
		return mlcore.ErrSuperseded
	}
	job.Checkpoint = raw
	return nil
}

func resetMLJobTransportFailures(ctx context.Context, q *db.Queries, job *db.MlJob) error {
	if q == nil || job == nil {
		return fmt.Errorf("transport checkpoint: missing job")
	}
	return q.ResetMLJobTransportFailures(ctx, &db.ResetMLJobTransportFailuresParams{ID: job.ID, LeaseToken: job.LeaseToken})
}

func mergeYieldCheckpoint(latest, previous []byte) ([]byte, error) {
	obj := checkpointFields(previous)
	for k, v := range checkpointFields(latest) {
		obj[k] = v
	}
	count, err := json.Marshal(yieldCount(obj["yields"]) + 1)
	if err != nil {
		return nil, err
	}
	obj["yields"] = count
	return json.Marshal(obj)
}

// Keep unrelated fields opaque so large identifiers survive a yield unchanged.
func checkpointFields(raw []byte) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return make(map[string]json.RawMessage)
	}
	return obj
}

func yieldCount(raw json.RawMessage) int {
	var count int
	if err := json.Unmarshal(raw, &count); err != nil || count < 0 {
		return 0
	}
	return count
}

func otherGPUKinds(ctx context.Context, self string) []string {
	// A skipped kind has no worker. Yielding for its queued rows would stall.
	skip := make(map[string]struct{})
	for _, name := range splitCSV(os.Getenv("ML_SKIP_KINDS")) {
		skip[name] = struct{}{}
	}
	whisperDevice := runtimecfg.Env(ctx, "WHISPER_DEVICE")
	diarizeDevice := runtimecfg.String(ctx, "diarize.device")
	var out []string
	for _, group := range mlWorkerKindGroups("") {
		if len(group) != 1 {
			continue
		}
		kind := group[0]
		if kind == self {
			continue
		}
		if _, dropped := skip[kind]; dropped {
			continue
		}
		if !kindUsesGPU(kind, whisperDevice, diarizeDevice) {
			continue
		}
		out = append(out, kind)
	}
	return out
}

func leaseLost(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return mlcore.ErrSuperseded
	}
	return err
}

func wantsKind(kinds []string, kind string) bool {
	for _, k := range kinds {
		if k == kind {
			return true
		}
	}
	return false
}

func kindCoolingDown(ctx context.Context, q *db.Queries, kind string) bool {
	rows, err := q.ListMLRuntimeHealth(ctx)
	if err != nil {
		return false
	}
	now := time.Now()
	for _, h := range rows {
		if h != nil && h.Kind == kind && h.RetryAt.Valid && h.RetryAt.Time.After(now) {
			return true
		}
	}
	return false
}

func coolDownKind(ctx context.Context, q *db.Queries, kind, lastErr string) {
	if e := q.RecordMLRuntimeFailure(ctx, &db.RecordMLRuntimeFailureParams{Kind: kind, LastError: lastErr}); e != nil {
		slog.Error("record runtime failure", "kind", kind, "error", e)
	}
	if e := q.CooldownMLKind(ctx, kind); e != nil {
		slog.Error("cooldown ml kind", "kind", kind, "error", e)
	}
}

var lastWhisperProbeOK time.Time

// transcribeRuntimeReady is true when this worker is not responsible for
// transcribe, or whisper-cli can actually start. A CUDA-linked binary
// without libcuda must not be claimed (WAV extract would run first).
func transcribeRuntimeReady(ctx context.Context, q *db.Queries, kinds []string) bool {
	if !wantsKind(kinds, "transcribe") {
		return true
	}
	if kindCoolingDown(ctx, q, "transcribe") {
		return false
	}
	if !lastWhisperProbeOK.IsZero() && time.Since(lastWhisperProbeOK) < 30*time.Second {
		return true
	}
	if err := probeWhisperCLI(ctx, loadWhisperConfig(ctx)); err != nil {
		slog.Warn("whisper-cli not runnable; skipping transcribe claims", "error", err)
		coolDownKind(ctx, q, "transcribe", err.Error())
		return false
	}
	if e := q.RecordMLRuntimeSuccess(ctx, "transcribe"); e != nil {
		slog.Error("record whisper probe recovery", "error", e)
	}
	lastWhisperProbeOK = time.Now()
	return true
}

func heartbeatML(ctx context.Context, q *db.Queries, job *db.MlJob, cancel context.CancelFunc) {
	t := time.NewTicker(45 * time.Second)
	defer t.Stop()
	leaseCheck := time.NewTicker(time.Second)
	defer leaseCheck.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-leaseCheck.C:
			checkCtx, done := context.WithTimeout(ctx, 2*time.Second)
			active, err := q.MLJobLeaseActive(checkCtx, job.ID, job.LeaseToken)
			done()
			if err != nil {
				// A slow read does not prove the lease was revoked. The existing
				// renewal heartbeat retains responsibility for database outages.
				slog.Warn("ml lease check unavailable", "id", uuidString(job.ID), "error", err)
				continue
			}
			if !active {
				slog.Warn("ml lease revoked", "id", uuidString(job.ID))
				cancel()
				return
			}
		case <-t.C:
			if n, err := q.HeartbeatMLJob(ctx, &db.HeartbeatMLJobParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil || n == 0 {
				slog.Warn("ml heartbeat lost", "id", uuidString(job.ID), "error", err)
				cancel()
				return
			}
		}
	}
}
