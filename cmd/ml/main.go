package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/analyzer"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/modelruntime"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/topics"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

func main() {
	if err := application.ValidateMLSecrets(); err != nil {
		slog.Error("refusing to start", "error", err)
		os.Exit(1)
	}
	if handled, err := runSelectedMLJobCommand(os.Args[1:]); handled {
		if err != nil {
			slog.Error("ML command failed", "error", err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdownTelemetry, err := observability.Setup(ctx)
	if err != nil {
		slog.Warn("OpenTelemetry setup failed; continuing without telemetry export", "error", err)
		shutdownTelemetry = func(context.Context) error { return nil }
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTelemetry(shutdownCtx); err != nil {
			slog.Warn("OpenTelemetry shutdown failed", "error", err)
		}
	}()

	slog.Info("Starting rewind-ml worker")

	conf, err := config.LoadConfig(ctx)
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}
	if conf.DatabaseRetries <= 0 {
		conf.DatabaseRetries = 10
	}

	downloadsDir := envOr("DOWNLOADS_DIR", "/downloads")
	primary := envOr("CONTEXT_MODEL", mlcore.DefaultContextModel)
	challengers := splitCSV(envOr("CONTEXT_MODEL_CHALLENGERS", "qwen3.5:4b"))
	ollamaHost := envOr("OLLAMA_HOST", "http://127.0.0.1:11434")

	logWhisperStartupInfo()
	ensureRuntime(ctx)

	pool, err := application.OpenDBPoolWithRetry(ctx, *conf)
	if err != nil {
		slog.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	dbc, err := db.NewDatabaseConnection(ctx, pool)
	if err != nil {
		slog.Error("failed to create database connection", "error", err)
		os.Exit(1)
	}
	defer dbc.Close()
	builtin.Defaults(dbc)
	if root, ok := plugin.LocalRoot(); ok {
		downloadsDir = root
	}
	if err := runtimecfg.Start(ctx, dbc, "ml"); err != nil {
		slog.Error("live settings initialization failed", "error", err)
		return
	}

	installRuntimeHealthHandler()
	modelruntime.StartSpeakerRuntime = func(op context.Context) error { return startSpeakerOperation(ctx, op) }
	go func() {
		if err := modelruntime.Serve(ctx, dbc); err != nil {
			slog.Error("model control server stopped", "error", err)
		}
	}()
	// This process has not claimed yet, so every processing row is locked_by
	// a dead process. A fresh heartbeat does not keep it. Requeue per row so
	// one diarize unique-index conflict cannot drop the rest of the batch.
	n, err := requeueOrphanedMLJobsOnStart(ctx, dbc.Queries(ctx), time.Now())
	logRequeuedMLJobs(n, err, "requeue orphaned ml jobs")

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = fmt.Sprintf("pid-%d", os.Getpid())
	}
	workerID := fmt.Sprintf("ml-%s", hostname)

	ollama := &mlcore.Ollama{BaseURL: ollamaHost, Model: primary}

	var jobEvents events.Hub
	go runMLMaintenance(ctx, dbc)
	go recoverMLLeases(ctx, dbc)
	go loopGPUUsed(ctx, dbc.Queries(ctx))
	go runTopicBackfill(ctx, dbc)

	// One context sequence. NUM_PARALLEL is Ollama's in-flight cap, not the number
	// of kind workers. ml.concurrent only caps CPU claim slots.
	const ollamaParallel = 1
	maybeStartOllama(ctx, ollamaParallel)
	maybeStartVision(ctx)
	startTextcls(ctx, dbc)
	startDiarize(ctx)
	startAudioEvents(ctx)
	startAlignment(ctx)
	startImageGen(ctx)
	startWhisperPool(ctx)
	go runVoiceCampaigns(ctx, dbc, downloadsDir, ollama)
	device := strings.ToLower(envOr("WHISPER_DEVICE", envOr("VISION_DEVICE", "cpu")))
	kindGroups := filterSkippedKindGroups(mlWorkerKindGroups(device), os.Getenv("ML_SKIP_KINDS"))
	var workers sync.WaitGroup
	for _, kinds := range kindGroups {
		wake, stop := jobEvents.Subscribe()
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer stop()
			mlWorker(ctx, dbc, fmt.Sprintf("%s-%s", workerID, kinds[0]), downloadsDir, ollama, wake, kinds)
		}()
	}
	wakeWorkers := func() { jobEvents.Notify("ml_jobs") }
	go db.RunListenLoop(ctx, dbc, []string{"ml_jobs"}, func(*pgconn.Notification) { wakeWorkers() }, wakeWorkers)

	slog.Info("rewind-ml worker started",
		"worker_id", workerID,
		"downloads", downloadsDir,
		"context_model", primary,
		"challengers", challengers,
		"ollama_host", ollamaHost,
		"ollama_num_parallel", ollamaParallel,
		"device", device,
		"workers", len(kindGroups),
	)

	<-ctx.Done()
	workers.Wait()
	stopWhisperPool()
	slog.Info("rewind-ml worker stopping")
}

func runTopicBackfill(ctx context.Context, dbc *db.DatabaseConnection) {
	store := topics.New(dbc)
	q := dbc.Queries(ctx)
	idle := time.NewTicker(time.Minute)
	defer idle.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		tenants, err := q.ListTopicTenants(ctx)
		if err != nil {
			slog.Warn("topic tenant enumeration", "error", err)
			tenants = nil
		}
		n := 0
		for _, tenant := range tenants {
			rowCtx := ctx
			if tenant.Valid && tenant.Bytes != [16]byte{} {
				rowCtx = plugin.WithTenantScope(ctx, tenant.String(), true)
			}
			bound, berr := store.Backfill(rowCtx, 200)
			n += bound
			if berr != nil {
				err = berr
				break
			}
		}
		if err != nil {
			slog.Warn("topic bind backfill", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
			}
			continue
		}
		if n > 0 {
			slog.Info("topic bind backfill", "windows", n)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-idle.C:
		}
	}
}

func recoverMLLeases(ctx context.Context, dbc *db.DatabaseConnection) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if dbc != nil && !runtimecfg.Bool(ctx, "ml.paused") {
			// Fresh leases stay with whoever holds them. A stale locked_at,
			// or a processing row with no locked_by, is the dead process.
			n, err := requeueOrphanedMLJobs(ctx, dbc.Queries(ctx), time.Now(), false)
			logRequeuedMLJobs(n, err, "recover ML leases")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func runMLMaintenance(ctx context.Context, dbc *db.DatabaseConnection) {
	var audit archiveAnalysisAudit
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if !runtimecfg.Bool(ctx, "ml.paused") {
			q := dbc.Queries(ctx)
			if err := recoverLiveAnalysis(ctx, dbc); err != nil {
				slog.Warn("resume live analysis", "error", err)
			}
			recoverFailedArchiveJobs(ctx, q)
			reconcileVoiceSampling(ctx, q)
			if n, err := q.ReconcileArchiveCaptions(ctx, &db.ReconcileArchiveCaptionsParams{
				QueueLimit: 32, FreshPriority: plugin.PriorityFresh, BacklogPriority: plugin.PriorityReleased,
				FirstPrompt: transcription.CPUPromptVersion, RecoveryPrompt: transcription.RetryPromptVersion,
			}); err != nil {
				slog.Warn("reconcile archive captions", "error", err)
			} else if n > 0 {
				slog.Info("queued missing archive captions", "videos", n)
			}
			if err := q.ReconcileRequestedVideoContext(ctx, mlcore.PromptVersion); err != nil {
				slog.Warn("advance requested video context", "error", err)
			}
			if err := clipready.RetryPendingEpisodeReady(ctx, q, 100); err != nil {
				slog.Warn("retry episode.ready events", "error", err)
			}
			releaseCardWhenFree(ctx, q)
			// Refresh a bounded batch outside the identity merge transaction.
			// Missing centers remain safe to use via the live query fallback.
			if _, err := q.RefreshFaceGroupCenters(ctx, 32); err != nil {
				slog.Warn("refresh face group centers", "error", err)
			}
			if err := enqueueSelectedFaceIndexes(ctx, dbc, q, vision.FromEnv()); err != nil {
				slog.Warn("enqueue face indexes", "error", err)
			}
			if runtimecfg.Bool(ctx, "ml.catchup") && runtimecfg.String(ctx, "audio_events.backfill") == "true" {
				if err := enqueueAudioEventsBackfill(ctx, dbc); err != nil {
					slog.Warn("enqueue audio dependencies", "error", err)
				}
			}
			if runtimecfg.Bool(ctx, "ml.catchup") {
				if err := enqueueTextcls(ctx, dbc); err != nil {
					slog.Warn("enqueue textcls jobs", "error", err)
				}
				if err := enqueueDiarizeBackfill(ctx, dbc); err != nil {
					slog.Warn("enqueue diarize jobs", "error", err)
				}

				if err := enqueueClipJudgmentBackfill(ctx, dbc); err != nil {
					slog.Warn("enqueue clip judgment jobs", "error", err)
				}
			}
			if err := q.PromoteRecentArchiveJobs(ctx, plugin.PriorityFresh); err != nil {
				slog.Warn("promote fresh archive jobs", "error", err)
			}
			if err := recoverWaitingContext(ctx, dbc); err != nil {
				slog.Warn("recover waiting context", "error", err)
			}
			if err := audit.tick(ctx, dbc); err != nil {
				slog.Warn("audit archive analysis", "error", err)
			}
			if err := analyzer.Tick(ctx, dbc); err != nil && !db.IsUndefinedColumnErr(err) {
				slog.Warn("analyzer refresh", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func maybeStartOllama(ctx context.Context, parallel int) {
	go superviseOllama(ctx, parallel)
}

func superviseOllama(ctx context.Context, parallel int) {
	host := envOr("OLLAMA_HOST", "http://127.0.0.1:11434")
	if !localHTTPHost(host) {
		slog.Info("OLLAMA_HOST is remote; not starting in-process ollama serve", "host", host)
		return
	}
	if _, err := exec.LookPath("ollama"); err != nil {
		slog.Info("ollama binary not on PATH; using OLLAMA_HOST only (will not pull models)")
		return
	}
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		started := time.Now()
		wait, ok := startOllama(ctx, parallel)
		if !ok {
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextRestartDelay(backoff)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-wait:
			slog.Warn("ollama serve exited; restarting")
			if time.Since(started) > 2*time.Minute {
				backoff = 2 * time.Second
			}
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextRestartDelay(backoff)
		}
	}
}

func startOllama(ctx context.Context, parallel int) (<-chan struct{}, bool) {
	if parallel < 1 {
		parallel = 2
	}
	cmd := exec.CommandContext(ctx, ollamaServeBinary(), "serve")
	cmd.Env = os.Environ()
	// Many context jobs share one loaded model; NUM_PARALLEL is that in-flight cap.
	cmd.Env = append(cmd.Env, "OLLAMA_MAX_LOADED_MODELS=8", fmt.Sprintf("OLLAMA_NUM_PARALLEL=%d", parallel))
	if os.Getenv("OLLAMA_NOPRUNE") == "" {
		cmd.Env = append(cmd.Env, "OLLAMA_NOPRUNE=true")
	}
	if os.Getenv("OLLAMA_NO_CLOUD") == "" {
		cmd.Env = append(cmd.Env, "OLLAMA_NO_CLOUD=true")
	}
	if os.Getenv("OLLAMA_FLASH_ATTENTION") == "" {
		cmd.Env = append(cmd.Env, "OLLAMA_FLASH_ATTENTION=true")
	}
	// The context-model blob is read off the Docker 9p mount with mmap disabled.
	// Ollama's default 5m load timeout expires while that copy is still running.
	if os.Getenv("OLLAMA_LOAD_TIMEOUT") == "" {
		cmd.Env = append(cmd.Env, "OLLAMA_LOAD_TIMEOUT=30m")
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		slog.Warn("ollama serve not started", "error", err)
		return nil, false
	}
	slog.Info("ollama serve started; models are installed explicitly, worker will not pull")
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			slog.Error("ollama serve exited", "error", err)
		}
	}()
	return done, true
}

func maybeStartVision(ctx context.Context) {
	host := envOr("VISION_URL", "http://127.0.0.1:3003")
	if !localHTTPHost(host) {
		slog.Info("VISION_URL is remote; not starting in-process vision server", "url", host)
		return
	}
	cwd := envOr("VISION_APP_DIR", "/opt/vision")
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		slog.Info("vision app dir missing; using VISION_URL only", "dir", cwd)
		return
	}
	go superviseVision(ctx, cwd)
}

func superviseVision(ctx context.Context, cwd string) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		started := time.Now()
		wait, ok := startVision(ctx, cwd)
		if !ok {
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextRestartDelay(backoff)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-wait:
			slog.Warn("vision server exited; restarting")
			if time.Since(started) > 2*time.Minute {
				backoff = 2 * time.Second
			}
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextRestartDelay(backoff)
		}
	}
}

func startVision(ctx context.Context, cwd string) (<-chan struct{}, bool) {
	args := []string{"app:app", "--host", "0.0.0.0", "--port", "3003", "--workers", "1"}
	python := filepath.Join(envOr("RUNTIME_DIR", defaultRuntimeDir), "vision", "bin", "python")
	var cmd *exec.Cmd
	if _, err := os.Stat(python); err == nil {
		cmd = exec.CommandContext(ctx, python, append([]string{"-m", "uvicorn"}, args...)...)
	} else if _, err := exec.LookPath("python3"); err == nil {
		cmd = exec.CommandContext(ctx, "python3", append([]string{"-m", "uvicorn"}, args...)...)
	} else if _, err := exec.LookPath("uvicorn"); err == nil {
		cmd = exec.CommandContext(ctx, "uvicorn", args...)
	} else {
		slog.Info("uvicorn/python3 not on PATH; using VISION_URL only")
		return nil, false
	}
	cmd.Dir = cwd
	cmd.Env = os.Environ()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		slog.Warn("vision server not started", "error", err)
		return nil, false
	}
	slog.Info("vision server started", "cwd", cwd, "listen", "http://0.0.0.0:3003")
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			slog.Error("vision server exited", "error", err)
		}
	}()
	return done, true
}

func localHTTPHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimPrefix(h, "http://")
	h = strings.TrimPrefix(h, "https://")
	return strings.HasPrefix(h, "127.0.0.1") || strings.HasPrefix(h, "localhost") || strings.HasPrefix(h, "0.0.0.0")
}

// mlWorkerKindGroups returns one single-kind queue per worker goroutine.
// device is ignored: CPU and CUDA/ROCm use the same split.
func mlWorkerKindGroups(device string) [][]string {
	_ = device
	// One queue and one worker goroutine per kind. Do not merge kinds into one
	// slice to serialize the GPU. GPU admission is a separate lock.
	groups := make([][]string, 0, len(plugin.MLWorkflows))
	for _, workflow := range plugin.MLWorkflows {
		if !workflow.NoWorker {
			groups = append(groups, []string{workflow.Kind})
		}
	}
	return groups
}

// filterSkippedKindGroups removes kinds named in skipCSV (comma-separated,
// spaces trimmed, empty entries ignored). A blank list returns groups
// unchanged. Groups left with no kinds are omitted so they are not started.
func filterSkippedKindGroups(groups [][]string, skipCSV string) [][]string {
	skip := splitCSV(skipCSV)
	if len(skip) == 0 {
		return groups
	}
	drop := make(map[string]struct{}, len(skip))
	for _, name := range skip {
		drop[name] = struct{}{}
	}
	out := make([][]string, 0, len(groups))
	for _, group := range groups {
		kept := make([]string, 0, len(group))
		removed := false
		for _, kind := range group {
			if _, ok := drop[kind]; ok {
				removed = true
				continue
			}
			kept = append(kept, kind)
		}
		if len(kept) == 0 {
			continue
		}
		if !removed {
			out = append(out, group)
			continue
		}
		out = append(out, kept)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

var textclsProcessExited = make(chan struct{}, 1)

func startTextcls(ctx context.Context, dbc *db.DatabaseConnection) {
	host := envOr("TEXTCLS_URL", "http://127.0.0.1:3004")
	if !localHTTPHost(host) {
		slog.Info("TEXTCLS_URL is remote; health is probed but the process is not started here", "url", host)
	}
	// Boot is a fresh process launch, not an automatic restart. A persisted
	// retry cap must not prevent a repaired runtime from starting after deploy.
	maybeStartTextcls(ctx)
	go runTextclsSupervisor(ctx, dbc)
}

func maybeStartTextcls(ctx context.Context) bool {
	host := envOr("TEXTCLS_URL", "http://127.0.0.1:3004")
	if !localHTTPHost(host) {
		slog.Info("TEXTCLS_URL is remote; not starting in-process textcls server", "url", host)
		return false
	}
	cwd := envOr("TEXTCLS_APP_DIR", "/opt/textcls")
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		slog.Info("textcls app dir missing; using TEXTCLS_URL only", "dir", cwd)
		return false
	}
	args := []string{"app:app", "--host", "0.0.0.0", "--port", "3004", "--workers", "1"}
	python := filepath.Join(envOr("RUNTIME_DIR", defaultRuntimeDir), "textcls", "bin", "python")
	var cmd *exec.Cmd
	if _, err := os.Stat(python); err == nil {
		cmd = exec.CommandContext(ctx, python, append([]string{"-m", "uvicorn"}, args...)...)
	} else if _, err := exec.LookPath("python3"); err == nil {
		cmd = exec.CommandContext(ctx, "python3", append([]string{"-m", "uvicorn"}, args...)...)
	} else if _, err := exec.LookPath("uvicorn"); err == nil {
		cmd = exec.CommandContext(ctx, "uvicorn", args...)
	} else {
		slog.Info("uvicorn/python3 not on PATH; using TEXTCLS_URL only")
		return false
	}
	textclsProcMu.Lock()
	if textclsCmd != nil {
		textclsProcMu.Unlock()
		return true
	}
	textclsProcMu.Unlock()
	cmd.Dir = cwd
	cmd.Env = os.Environ()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		slog.Warn("textcls server not started", "error", err)
		return false
	}
	noteTextclsStarted(cmd)
	slog.Info("textcls server started", "cwd", cwd, "listen", "http://0.0.0.0:3004")
	go func() {
		err := cmd.Wait()
		if err != nil && ctx.Err() == nil {
			slog.Error("textcls server exited", "error", err)
		}
		noteTextclsExited(cmd)
		if ctx.Err() != nil {
			return
		}
		select {
		case textclsProcessExited <- struct{}{}:
		default:
		}
	}()
	return true
}
