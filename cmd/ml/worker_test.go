package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/vision"
)

func TestMLJobOutcomeInfrastructure(t *testing.T) {
	err := fmt.Errorf("%w: whisper.cpp needs a CUDA runtime", mlcore.ErrInfrastructure)
	status, lastErr, retry := mlJobOutcome(err, 0)
	if status != "waiting_model" {
		t.Fatalf("status=%s want waiting_model", status)
	}
	if retry != 120 {
		t.Fatalf("retrySeconds=%d want 120", retry)
	}
	if lastErr == "" {
		t.Fatal("expected last error")
	}
	status, _, retry = mlJobOutcome(err, 3)
	if status != "waiting_model" || retry != 7200 {
		t.Fatalf("status=%s retry=%d", status, retry)
	}
	status, _, retry = mlJobOutcome(err, 4)
	if status != "failed" || retry != 0 {
		t.Fatalf("status=%s retry=%d", status, retry)
	}
}

func TestMLJobOutcomeWaitingModel(t *testing.T) {
	err := fmt.Errorf("%w: whisper model not found", mlcore.ErrWaitingModel)
	status, _, retry := mlJobOutcome(err, 0)
	if status != "waiting_model" || retry != 120 {
		t.Fatalf("status=%s retry=%d", status, retry)
	}
	status, _, retry = mlJobOutcome(err, 3)
	if status != "waiting_model" || retry != 7200 {
		t.Fatalf("status=%s retry=%d", status, retry)
	}
	status, _, retry = mlJobOutcome(err, 4)
	if status != "failed" || retry != 0 {
		t.Fatalf("status=%s retry=%d", status, retry)
	}
}

func TestMLJobOutcomeResourceWaitsDoNotBurnFailureBudget(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("%w: free VRAM is below 5120 MB", mlcore.ErrWaitingModel),
		errors.New("waiting_model: waiting_capacity"),
	} {
		status, lastErr, retry := mlJobOutcome(err, 10)
		if status != "queued" || retry != 30 || lastErr == "" {
			t.Fatalf("err=%v => status=%s retry=%d lastErr=%q", err, status, retry, lastErr)
		}
		if shouldCapMLJob(&db.MlJob{AttemptCapCount: 100}, err, status, 50) {
			t.Fatalf("resource wait %v should not be capped", err)
		}
		if shouldCooldownRuntime(err) {
			t.Fatalf("resource wait %v should not cool down runtime", err)
		}
	}
}

func TestMLJobOutcomeInvalidProviderJudgmentIsTerminal(t *testing.T) {
	err := errors.New("invalid provider judgment: hook probabilities must sum to one")
	status, last, retry := mlJobOutcome(err, 0)
	if status != "failed" || retry != 0 || last != err.Error() {
		t.Fatalf("status=%s retry=%d last=%s", status, retry, last)
	}
}

func TestMLJobOutcomeOrdinaryRetry(t *testing.T) {
	status, _, retry := mlJobOutcome(errors.New("whisper.cpp failed: boom"), 0)
	if status != "retry_wait" || retry != 60 {
		t.Fatalf("status=%s retry=%d", status, retry)
	}
	status, _, retry = mlJobOutcome(errors.New("whisper.cpp failed: boom"), 2)
	if status != "retry_wait" || retry != 900 {
		t.Fatalf("status=%s retry=%d", status, retry)
	}
	status, _, retry = mlJobOutcome(errors.New("whisper.cpp failed: boom"), 3)
	if status != "failed" || retry != 0 {
		t.Fatalf("status=%s retry=%d", status, retry)
	}
}

func TestClaimSlotLimitContextSharesModel(t *testing.T) {
	if got := claimSlotLimit([]string{"context_windows", "refine_boundaries"}, 8, nil, "", ""); got != 8 {
		t.Fatalf("mixed slots=%d want 8; several kinds must not collapse to 1", got)
	}
	if got := claimSlotLimit([]string{"context_windows"}, 8, &mlcore.Ollama{}, "", ""); got != 1 {
		t.Fatalf("uncanaried slots=%d want 1", got)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": map[string]string{"role": "assistant", "content": `{"ok":true}`},
		})
	}))
	t.Cleanup(srv.Close)
	hot := &mlcore.Ollama{BaseURL: srv.URL, HTTP: srv.Client()}
	if err := hot.Canary(context.Background(), "qwen3.8:27b", "sha256:hot"); err != nil {
		t.Fatal(err)
	}
	if got := claimSlotLimit([]string{"context_windows"}, 8, hot, "", ""); got != 1 {
		t.Fatalf("hot context slots=%d want 1", got)
	}
	if got := claimSlotLimit([]string{"transcribe"}, 2, nil, "cpu", ""); got != 2 {
		t.Fatalf("transcribe slots=%d want concurrent", got)
	}
	if got := claimSlotLimit([]string{"refine_boundaries"}, 0, nil, "cuda", "cuda"); got != 4 {
		t.Fatalf("cpu slots=%d want default 4", got)
	}
	if got := claimSlotLimit([]string{"visual_index"}, 0, nil, "", ""); got != 1 {
		t.Fatalf("visual slots=%d want 1", got)
	}
}

func TestMLJobOutcomeYieldAndSuccess(t *testing.T) {
	status, _, _ := mlJobOutcome(nil, 0)
	if status != "succeeded" {
		t.Fatalf("nil err status=%s", status)
	}
	status, lastErr, retry := mlJobOutcome(vision.ErrYield, 1)
	if status != "queued" || lastErr != "" || retry != 5 {
		t.Fatalf("yield outcome=(%s,%q,%d), want queued/no error/5s", status, lastErr, retry)
	}
	peer := peerYield("clip_judgment", "11111111-1111-1111-1111-111111111111", 15)
	status, lastErr, retry = mlJobOutcome(peer, 2)
	if status != "queued" || lastErr != "yielded to clip_judgment 11111111-1111-1111-1111-111111111111" || retry != 15 {
		t.Fatalf("peer yield outcome=(%s,%q,%d)", status, lastErr, retry)
	}
	if shouldCooldownRuntime(peer) {
		t.Fatal("peer yield must not cool down the kind")
	}
	status, _, retry = mlJobOutcome(peer, 4)
	if status != "queued" || retry != 15 {
		t.Fatalf("peer yield took the failure path: status=%s retry=%d", status, retry)
	}
	open := openCardYield()
	status, lastErr, retry = mlJobOutcome(open, 3)
	if status != "queued" || lastErr != "yielded to an open caption or speaker model" || retry != 5 {
		t.Fatalf("open-card yield outcome=(%s,%q,%d)", status, lastErr, retry)
	}
	if shouldCooldownRuntime(open) {
		t.Fatal("open-card yield must not cool down the kind")
	}
	status, lastErr, retry = mlJobOutcome(mlcore.ErrSuperseded, 4)
	if status != "superseded" || lastErr == "" || retry != 0 {
		t.Fatalf("superseded outcome=(%s,%q,%d)", status, lastErr, retry)
	}
}

type fakeYieldStore struct {
	row     *db.MlJob
	readErr error
	changed int64
	write   *db.UpdateMLJobProgressParams
}

func (s *fakeYieldStore) GetMLJob(context.Context, pgtype.UUID) (*db.MlJob, error) {
	return s.row, s.readErr
}

func (s *fakeYieldStore) UpdateMLJobProgress(_ context.Context, params *db.UpdateMLJobProgressParams) (int64, error) {
	s.write = params
	return s.changed, nil
}

func TestCheckpointYieldsRequireFreshOwnedProgress(t *testing.T) {
	lease := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	readErr := errors.New("read unavailable")
	current := &db.MlJob{Status: "processing", LeaseToken: lease, Checkpoint: []byte(`{"cursor":9007199254740993,"yields":2}`)}
	for _, reset := range []bool{false, true} {
		for _, tc := range []struct {
			name      string
			store     fakeYieldStore
			wantErr   error
			wantWrite bool
		}{
			{"read error", fakeYieldStore{readErr: readErr}, readErr, false},
			{"deleted", fakeYieldStore{readErr: pgx.ErrNoRows}, mlcore.ErrSuperseded, false},
			{"reassigned", fakeYieldStore{row: &db.MlJob{Status: "processing"}}, mlcore.ErrSuperseded, false},
			{"paused", fakeYieldStore{row: &db.MlJob{Status: "paused", LeaseToken: lease}}, mlcore.ErrSuperseded, false},
			{"lease lost during write", fakeYieldStore{row: current}, mlcore.ErrSuperseded, true},
			{"owned", fakeYieldStore{row: current, changed: 1}, nil, true},
		} {
			t.Run(fmt.Sprintf("%s/reset=%t", tc.name, reset), func(t *testing.T) {
				const original = `{"cursor":1,"yields":1}`
				job := &db.MlJob{ID: pgtype.UUID{Bytes: [16]byte{2}, Valid: true}, LeaseToken: lease, Checkpoint: []byte(original)}
				err := updateMLJobYields(context.Background(), &tc.store, job, reset)
				if !errors.Is(err, tc.wantErr) || (tc.store.write != nil) != tc.wantWrite {
					t.Fatalf("err=%v, wrote=%t", err, tc.store.write != nil)
				}
				if err != nil {
					if string(job.Checkpoint) != original {
						t.Fatalf("advanced local checkpoint after error: %s", job.Checkpoint)
					}
					return
				}
				want := `{"cursor":9007199254740993,"yields":3}`
				if reset {
					want = `{"cursor":9007199254740993,"yields":0}`
				}
				write := tc.store.write
				if write.ID != job.ID || write.LeaseToken != lease || string(write.Checkpoint) != want || string(job.Checkpoint) != want {
					t.Fatalf("write=%+v local=%s, want %s", write, job.Checkpoint, want)
				}
			})
		}
	}
}

func TestCheckpointYieldPreservesKeys(t *testing.T) {
	got, err := mergeYieldCheckpoint(
		[]byte(`{"message":"Saved chunk 1/2","phase":"chunk"}`),
		[]byte(`{"slice_start":1.5,"slice_end":90,"message":"old","yields":2}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(got, &obj); err != nil {
		t.Fatal(err)
	}
	if obj["yields"] != float64(3) {
		t.Fatalf("yields=%v (%T)", obj["yields"], obj["yields"])
	}
	if obj["message"] != "Saved chunk 1/2" || obj["phase"] != "chunk" || obj["slice_start"] != 1.5 || obj["slice_end"] != float64(90) {
		t.Fatalf("checkpoint=%v", obj)
	}
	again, err := mergeYieldCheckpoint(got, got)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(again, &obj); err != nil {
		t.Fatal(err)
	}
	if obj["yields"] != float64(4) || obj["message"] != "Saved chunk 1/2" {
		t.Fatalf("second yield=%v", obj)
	}
	for _, raw := range [][]byte{nil, {}, []byte(""), []byte("null"), []byte("[]"), []byte(`"nope"`), []byte("{}")} {
		got, err = mergeYieldCheckpoint(raw, nil)
		if err != nil {
			t.Fatalf("raw %q: %v", raw, err)
		}
		obj = map[string]any{}
		if err := json.Unmarshal(got, &obj); err != nil {
			t.Fatal(err)
		}
		if len(obj) != 1 || obj["yields"] != float64(1) {
			t.Fatalf("raw %q => %v", raw, obj)
		}
	}
}

func TestCheckpointYieldBackoff(t *testing.T) {
	for i, want := range []int32{5, 15, 60, 300, 300} {
		checkpoint, err := json.Marshal(map[string]int{"yields": i + 1})
		if err != nil {
			t.Fatal(err)
		}
		if got := yieldBackoff(checkpoint); got != want {
			t.Errorf("yield %d retry=%d want %d", i+1, got, want)
		}
	}
	if got := yieldBackoff([]byte(`{"yields":0}`)); got != 5 {
		t.Fatalf("reset yield retry=%d want 5", got)
	}
}

func TestTransportLossOutcomeBackoff(t *testing.T) {
	err := errors.New("dial tcp: connection refused")
	for i, want := range []struct {
		status string
		retry  int32
	}{{"queued", 120}, {"queued", 600}, {"waiting_model", 1800}, {"waiting_model", 1800}} {
		status, last, retry := transportLossOutcome(int32(i+1), err)
		if status != want.status || retry != want.retry || last != err.Error() {
			t.Errorf("loss %d outcome=(%s,%q,%d), want (%s,%q,%d)", i+1, status, last, retry, want.status, err.Error(), want.retry)
		}
	}
}

func TestMLJobAttemptCapUsesPostRolloutClaims(t *testing.T) {
	err := errors.New("model request failed")
	job := &db.MlJob{Kind: "context_windows", Attempts: 213, AttemptCapCount: 0}
	if shouldCapMLJob(job, err, "retry_wait", 50) {
		t.Fatal("historical attempts should not immediately exhaust the new cap")
	}
	job.AttemptCapCount = 50
	if !shouldCapMLJob(job, err, "retry_wait", 50) {
		t.Fatal("post-rollout attempts should exhaust the cap")
	}
	if shouldCapMLJob(job, vision.ErrYield, "queued", 50) {
		t.Fatal("a successful checkpoint yield on the final permitted claim must not exhaust the retry budget")
	}
	job.Kind = "transcribe"
	if !shouldCapMLJob(job, err, "retry_wait", 50) {
		t.Fatal("transcription retries must honor the generic cap")
	}
	job.Kind = "context_windows"
	if shouldCapMLJob(job, context.Canceled, "queued", 50) {
		t.Fatal("graceful shutdown must not exhaust the cap")
	}
}

func TestDiarizeTransportEOFIsInfrastructure(t *testing.T) {
	samples := []error{
		io.EOF,
		fmt.Errorf("read: %w", io.EOF),
		io.ErrUnexpectedEOF,
		errors.New(`Post "http://127.0.0.1:3005/v1/diarize": EOF`),
		errors.New("read tcp 127.0.0.1:3005: connection reset by peer"),
		errors.New("write: broken pipe"),
	}
	for _, sample := range samples {
		got := diarizeSidecarError(sample)
		if !errors.Is(got, mlcore.ErrInfrastructure) {
			t.Fatalf("%v does not unwrap to infrastructure: %v", sample, got)
		}
		if shouldCooldownRuntime(got) {
			t.Fatalf("%v must not cool the runtime", sample)
		}
		status, _, retry := mlJobOutcome(got, 0)
		if status != "queued" || retry != 120 {
			t.Fatalf("%v outcome=(%s,%d)", sample, status, retry)
		}
		status, _, retry = mlJobOutcome(got, 4)
		if status != "queued" || retry != 120 {
			t.Fatalf("%v must stay queued, got (%s,%d)", sample, status, retry)
		}
	}
	kept := diarizeSidecarError(fmt.Errorf("waiting_model: %w", io.EOF))
	if !errors.Is(kept, mlcore.ErrWaitingModel) || errors.Is(kept, mlcore.ErrInfrastructure) {
		t.Fatalf("waiting_model must stay waiting_model, got %v", kept)
	}
	plain := diarizeSidecarError(errors.New("diarize turn has non-positive duration"))
	if plain.Error() != "diarize turn has non-positive duration" || errors.Is(plain, mlcore.ErrInfrastructure) {
		t.Fatalf("content error changed class: %v", plain)
	}
}

func TestPoisonedDiarizeCUDAErrorTriggersBoundedRecovery(t *testing.T) {
	if !isPoisonedDiarizeCUDAError(errors.New("diarize HTTP 503: cuda_context_poisoned")) {
		t.Fatal("sanitized poisoned-context response was not recognized")
	}
	if !isPoisonedDiarizeCUDAError(errors.New("CUDA unknown error: Sticky error detected; cuStreamIsCapturing")) {
		t.Fatal("known CUDA sticky error was not recognized")
	}
	if !isPoisonedDiarizeCUDAError(errors.New("CUDA error: unknown error")) {
		t.Fatal("unknown CUDA context error was not recognized")
	}
	if isPoisonedDiarizeCUDAError(errors.New("torch.AcceleratorError: CUDA out of memory")) {
		t.Fatal("CUDA memory pressure was treated as a poisoned context")
	}
	if isPoisonedDiarizeCUDAError(errors.New("diarize turn has invalid duration")) {
		t.Fatal("ordinary input error was treated as poisoned CUDA")
	}

	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	var window time.Time
	count := 0
	for attempt := 0; attempt < diarizeRestartLimit; attempt++ {
		var wait time.Duration
		window, count, wait = diarizeRestartBudget(now.Add(time.Duration(attempt)*time.Second), window, count)
		if wait != 0 || count != attempt+1 {
			t.Fatalf("restart %d: window=%s count=%d wait=%s", attempt+1, window, count, wait)
		}
	}
	window, count, wait := diarizeRestartBudget(now.Add(4*time.Second), window, count)
	if count != diarizeRestartLimit || wait <= 0 || wait > diarizeRestartWindow {
		t.Fatalf("over-budget restart: count=%d wait=%s", count, wait)
	}
	_, count, wait = diarizeRestartBudget(now.Add(diarizeRestartWindow), window, count)
	if count != 1 || wait != 0 {
		t.Fatalf("restart budget did not recover after cooldown: count=%d wait=%s", count, wait)
	}
}

func TestRuntimeCooldownIgnoresCancellationAndSharesTextclsGroup(t *testing.T) {
	if !shouldCooldownRuntime(textclsWaiting(errors.New("connection refused"))) {
		t.Fatal("unavailable model should cool down its worker kind")
	}
	if shouldCooldownRuntime(errors.Join(mlcore.ErrWaitingModel, context.Canceled)) {
		t.Fatal("lease cancellation should not cool down the runtime")
	}
	if shouldCooldownRuntime(fmt.Errorf("waiting_assets: transcript missing")) || shouldCooldownRuntime(fmt.Errorf("waiting_model: waiting_capacity")) {
		t.Fatal("asset or capacity waits should not cool down the runtime")
	}
	if shouldCooldownRuntime(fmt.Errorf("%w: free VRAM is below 2048 MB", mlcore.ErrWaitingModel)) {
		t.Fatal("low VRAM must not cool the kind")
	}
	if shouldCooldownRuntime(fmt.Errorf("%w: whisper pool is down for vid", mlcore.ErrWaitingModel)) {
		t.Fatal("an empty whisper pool must not cool down the kind")
	}
	want := []string{"comment_classify", "speech_tone"}
	got := runtimeCooldownKinds("speech_tone")
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("textcls cooldown kinds=%v, want %v", got, want)
	}
}

func TestMLJobOutcomeNoAudioSucceeded(t *testing.T) {
	err := fmt.Errorf("%w: Output file #0 does not contain any stream", errNoAudio)
	status, lastErr, retry := mlJobOutcome(err, 0)
	if status != "succeeded" {
		t.Fatalf("status=%s want succeeded", status)
	}
	if retry != 0 {
		t.Fatalf("retry=%d want 0", retry)
	}
	if lastErr == "" {
		t.Fatal("expected last_error note")
	}
	if status == "waiting_model" || status == "retry_wait" {
		t.Fatalf("mute video must not cool down or retry: %s", status)
	}
}

func TestMLJobOutcomeWaitingAssets(t *testing.T) {
	status, lastErr, retry := mlJobOutcome(fmt.Errorf("waiting_assets: video not found"), 0)
	if status != "waiting_assets" || retry != 120 {
		t.Fatalf("status=%s retry=%d", status, retry)
	}
	if lastErr == "no rows in result set" {
		t.Fatal("raw ErrNoRows leaked into last_error")
	}
	status, _, retry = mlJobOutcome(fmt.Errorf("waiting_assets: video not found"), 3)
	if status != "waiting_assets" || retry != 7200 {
		t.Fatalf("status=%s retry=%d", status, retry)
	}
	status, _, retry = mlJobOutcome(fmt.Errorf("waiting_assets: video not found"), 4)
	if status != "failed" || retry != 0 {
		t.Fatalf("status=%s retry=%d", status, retry)
	}
}

func TestSpeechToneTranscriptReadinessSeparatesMissingDurationFromPartialTranscript(t *testing.T) {
	partial := &db.VideoTranscript{
		Coverage: []byte(`[[0,50]]`),
		Cues:     []byte(`[{"start":0,"end":50,"text":"speech"}]`),
	}
	err := speechToneTranscriptReadiness(100, partial)
	status, lastErr, retry := mlJobOutcome(err, 100)
	if status != "queued" || lastErr != "yielded to transcript completion" || retry != 120 {
		t.Fatalf("status=%s error=%q retry=%d, want queued yield after 120s", status, lastErr, retry)
	}
	if shouldCapMLJob(&db.MlJob{AttemptCapCount: 100}, err, status, 50) {
		t.Fatal("transcript readiness yield was capped")
	}

	err = speechToneTranscriptReadiness(0, partial)
	status, _, retry = mlJobOutcome(err, 0)
	if status != "waiting_assets" || retry != 120 {
		t.Fatalf("unknown duration status=%s retry=%d; want bounded waiting_assets", status, retry)
	}
	status, _, retry = mlJobOutcome(err, 4)
	if status != "failed" || retry != 0 {
		t.Fatalf("unknown duration over-budget status=%s retry=%d; want failed", status, retry)
	}

	complete := &db.VideoTranscript{
		Coverage: []byte(`[[0,100]]`),
		Cues:     []byte(`[{"start":0,"end":100,"text":"speech"}]`),
	}
	if err := speechToneTranscriptReadiness(100, complete); err != nil {
		t.Fatalf("complete transcript readiness: %v", err)
	}
}

func TestLeaseLost(t *testing.T) {
	if got := leaseLost(pgx.ErrNoRows); !errors.Is(got, mlcore.ErrSuperseded) {
		t.Fatalf("want superseded, got %v", got)
	}
	other := errors.New("db down")
	if got := leaseLost(other); !errors.Is(got, other) {
		t.Fatalf("want passthrough, got %v", got)
	}
}

func TestIdleClaimWait(t *testing.T) {
	if got := idleClaimWait(true); got != 30*time.Second {
		t.Fatalf("empty claim wait=%s want 30s", got)
	}
	if got := idleClaimWait(false); got != 3*time.Second {
		t.Fatalf("busy wait=%s want 3s", got)
	}
}
