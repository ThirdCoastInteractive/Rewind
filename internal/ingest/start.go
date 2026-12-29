// Package ingest moves downloaded media into the archive. Derived playback
// assets (preview, seek sprites, waveform) run on a separate worker pool.
package ingest

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/storage"
)

// assetCatchupLockID is a session-level advisory lock so only one ingest
// process runs asset catchup / probe backfill at a time.
const assetCatchupLockID int64 = 76001

const (
	ingestWorkerSlots    = 32
	ingestIdlePoll       = 30 * time.Second
	assetCatchupBusyPoll = 30 * time.Second
	assetCatchupIdlePoll = 8 * time.Minute
	linkHarvestPoll      = 30 * time.Second
	stuckJobRecoveryPoll = 2 * time.Minute
)

// Start runs ingest workers, asset workers, and background loops until ctx is cancelled.
// INGEST_WORKERS / ASSET_WORKERS, whisper enqueue, and spool/downloads paths are read from env.
func Start(ctx context.Context, dbc *db.DatabaseConnection, conf *config.Config) error {
	if dbc == nil {
		return fmt.Errorf("ingest: nil database connection")
	}
	if conf == nil {
		return fmt.Errorf("ingest: nil config")
	}

	if err := runtimecfg.Start(ctx, dbc, "ingest"); err != nil {
		return fmt.Errorf("ingest settings: %w", err)
	}

	slog.Info("ingest paths",
		"downloads", downloadsDir(),
		"spool", spoolDir(),
		"whisper_enqueue", "ml_jobs.transcribe",
	)

	slog.Info("Recovering stuck ingest jobs from previous service instances")
	if n, err := dbc.Queries(ctx).RecoverStuckIngestJobs(ctx); err != nil {
		slog.Error("failed to recover stuck ingest jobs", "error", err)
	} else if n > 0 {
		slog.Info("ingest jobs requeued", "count", n, "reason", "stale heartbeat on startup")
	}
	failExcessiveRetryIngest(ctx, dbc, false)

	// Repair video.created rows missed before the indexed lookup. A second start inserts 0.
	if inserted, err := clipready.BackfillVideoCreated(ctx, dbc, time.Time{}); err != nil {
		slog.Warn("video.created backfill", "error", err)
	} else {
		slog.Info("video.created backfill", "inserted", inserted)
	}

	go recoverStuckIngestJobsLoop(ctx, dbc)
	go reconcileOpenCaptureVideosLoop(ctx, dbc)

	workers := envInt("INGEST_WORKERS", 2)
	assetWorkers := envInt("ASSET_WORKERS", 2)
	wake := make(chan struct{}, 1)
	signalWake := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	go db.RunListenLoop(ctx, dbc, []string{"ingest_jobs"}, func(*pgconn.Notification) {
		signalWake()
	}, signalWake)

	// processing.ingest_workers / processing.asset_workers are the live caps;
	// surplus slots park in WaitWorker.
	slog.Info("Ingest workers started", "ingest_workers", workers, "asset_workers", assetWorkers, "slots", ingestWorkerSlots)
	var workerWG sync.WaitGroup
	for i := 0; i < ingestWorkerSlots; i++ {
		workerWG.Add(2)
		go func(index int) { defer workerWG.Done(); ingestWorker(ctx, dbc, wake, index) }(i)
		go func(index int) { defer workerWG.Done(); assetWorker(ctx, dbc, wake, index) }(i)
	}

	go runAssetCatchupLoop(ctx, dbc)
	go runLinkHarvestLoop(ctx, dbc)
	go runStoragePurgeLoop(ctx, dbc)

	<-ctx.Done()
	slog.Info("Ingest service stopping")
	drained := make(chan struct{})
	go func() { workerWG.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-time.After(10 * time.Second):
		slog.Warn("ingest worker shutdown deadline reached; remaining claims recover through stale-heartbeat recovery")
	}
	return nil
}

func runStoragePurgeLoop(ctx context.Context, dbc *db.DatabaseConnection) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-storage.CleanupWake():
		}
		count, err := storage.PurgeDue(ctx, dbc, time.Now().UTC(), storage.MediaRoot())
		if err != nil {
			slog.Error("storage purge worker failed", "error", err)
			continue
		}
		if count > 0 {
			slog.Info("storage deletion purge completed", "count", count)
		}
	}
}

// recoverStuckIngestJobsLoop requeues processing jobs whose heartbeat
// (updated_at) is older than 5 minutes. A live job writes that column at
// least every 60s, so one restart raises attempts by 1 on the next claim
// instead of resetting the same job until the attempt cap.
func recoverStuckIngestJobsLoop(ctx context.Context, dbc *db.DatabaseConnection) {
	ticker := time.NewTicker(stuckJobRecoveryPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if n, err := dbc.Queries(ctx).RecoverStuckIngestJobs(ctx); err != nil {
				slog.Error("periodic: failed to recover stuck ingest jobs", "error", err)
			} else if n > 0 {
				slog.Info("ingest jobs requeued", "count", n, "reason", "stale heartbeat")
			}
			failExcessiveRetryIngest(ctx, dbc, true)
		}
	}
}

func runAssetCatchupLoop(ctx context.Context, dbc *db.DatabaseConnection) {
	conn, err := dbc.Acquire(ctx)
	if err != nil {
		slog.Warn("asset catchup: acquire connection failed", "error", err)
		return
	}
	defer conn.Release()

	q := db.New(conn)
	acquired, err := q.TryAdvisoryLock(ctx, assetCatchupLockID)
	if err != nil {
		slog.Warn("asset catchup lock error", "error", err)
		return
	}
	if !acquired {
		slog.Info("asset catchup skipped; another process holds the lock")
		return
	}
	defer func() {
		_, _ = q.AdvisoryUnlock(context.Background(), assetCatchupLockID)
	}()

	ctx = withSharedFFmpeg(ctx)
	go runArchiveTailLoop(ctx, dbc)
	recoverOrphanedVideoPaths(ctx, dbc)
	runProbeBackfill(ctx, dbc)

	interval := assetCatchupBusyPoll
	for {
		if ctx.Err() != nil {
			return
		}
		runRemoteMasterCatchup(ctx, dbc)
		n := runAssetCatchupUnit(ctx, dbc)
		if n == 0 {
			interval = assetCatchupIdlePoll
		} else {
			interval = assetCatchupBusyPoll
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func runLinkHarvestLoop(ctx context.Context, dbc *db.DatabaseConnection) {
	ticker := time.NewTicker(linkHarvestPoll)
	defer ticker.Stop()
	for {
		runLinkHarvestUnit(ctx, dbc)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
