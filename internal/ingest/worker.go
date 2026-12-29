package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"

	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

// startHeartbeat begins a background goroutine that periodically touches updated_at
// on a processing ingest job. This prevents the recovery goroutine from resetting
// long-running asset jobs back to "queued".
// Returns a cancel function that must be called when processing finishes.
func startHeartbeat(ctx context.Context, q *db.Queries, jobID pgtype.UUID) context.CancelFunc {
	hbCtx, cancel := context.WithCancel(ctx)
	write := func() {
		if err := q.HeartbeatIngestJob(hbCtx, &db.HeartbeatIngestJobParams{
			Progress: ingestProgressJSON(ctx),
			ID:       jobID,
		}); err != nil && hbCtx.Err() == nil {
			slog.Warn("heartbeat failed for ingest job", "job_id", jobID, "error", err)
		}
	}
	write()
	go func() {
		ticker := time.NewTicker(ingestHeartbeatEvery)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				write()
			}
		}
	}()
	return cancel
}

func ingestWorker(ctx context.Context, dbc *db.DatabaseConnection, wake <-chan struct{}, index int) {
	claimWorker(ctx, dbc, wake, index, "processing.ingest_workers", false)
}

func assetWorker(ctx context.Context, dbc *db.DatabaseConnection, wake <-chan struct{}, index int) {
	claimWorker(ctx, dbc, wake, index, "processing.asset_workers", true)
}

func claimWorker(ctx context.Context, dbc *db.DatabaseConnection, wake <-chan struct{}, index int, workerKey string, assetJobs bool) {
	q := dbc.Queries(ctx)
	kind := "ingest"
	if assetJobs {
		kind = "assets"
	}

	for {
		if ctx.Err() != nil {
			return
		}

		for {
			if !runtimecfg.WaitWorker(ctx, workerKey, index) {
				return
			}
			// Fail capped queued rows immediately before every claim attempt.
			// The periodic sweep remains as a recovery path, but capped work
			// cannot wait for its next timer tick to become terminal.
			failExcessiveRetryIngest(ctx, dbc, false)
			job, err := q.DequeueIngestJob(ctx, &db.DequeueIngestJobParams{
				AssetJobs:          assetJobs,
				PriorityCreatorIds: runtimecfg.PriorityCreatorIDs(ctx),
			})
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					break
				}
				slog.Error("failed to dequeue ingest job", "kind", kind, "error", err)
				time.Sleep(2 * time.Second)
				break
			}

			jobCtx, captureErr := runtimecfg.Job(ctx, dbc, "ingest", job.IngestJobID)
			if captureErr != nil {
				if assetJobs && ctx.Err() != nil {
					requeueInterruptedAsset(ctx, q, job)
					return
				}
				message := captureErr.Error()
				_ = q.MarkIngestJobFailed(ctx, &db.MarkIngestJobFailedParams{ID: job.IngestJobID, LastError: &message})
				noteIngestFailure(ctx, q, assetJobs, job, message)
				continue
			}
			jobCtx = withSharedFFmpeg(jobCtx)
			jobCtx = withIngestProgress(jobCtx)
			jobCtx = ffmpeg.WithProgressFunc(jobCtx, func(p ffmpeg.Progress) {
				noteFFmpegProgress(jobCtx, p)
			})
			jobCtx, endJob := observability.Start(jobCtx, "job."+kind,
				attribute.String("job.kind", kind),
				attribute.String("job.id", job.IngestJobID.String()),
			)
			if job.VideoID.Valid {
				if err := q.SetIngestJobVideo(ctx, &db.SetIngestJobVideoParams{
					VideoID: job.VideoID,
					ID:      job.IngestJobID,
				}); err != nil {
					slog.Warn("stamp ingest video", "ingest_job_id", job.IngestJobID, "error", err)
				}
			}
			// Asset jobs hold the heartbeat while seek/waveform/preview run.
			// Ingest jobs finish after publish, so this is usually brief.
			// The first write is immediate; later writes are at least every 60s.
			stopHeartbeat := startHeartbeat(jobCtx, q, job.IngestJobID)

			func() {
				var runErr error
				defer func() { endJob(runErr) }()
				defer stopHeartbeat()
				defer func() {
					if assetJobs && ctx.Err() != nil {
						stopHeartbeat()
						requeueInterruptedAsset(ctx, q, job)
					}
				}()
				defer func() {
					if r := recover(); r != nil {
						errMsg := fmt.Sprintf("panic: %v", r)
						runErr = errors.New(errMsg)
						slog.Error("ingest job panicked", "kind", kind, "ingest_job_id", job.IngestJobID, "panic", r)
						_ = q.MarkIngestJobFailed(ctx, &db.MarkIngestJobFailedParams{ID: job.IngestJobID, LastError: &errMsg})
						noteIngestFailure(ctx, q, assetJobs, job, errMsg)
					}
				}()

				if assetJobs {
					runErr = processAssetRegenerationJob(jobCtx, q, job)
				} else {
					runErr = processIngestJob(jobCtx, dbc, q, job)
				}
				if runErr != nil && !(assetJobs && ctx.Err() != nil) {
					slog.Error("ingest job failed", "kind", kind, "ingest_job_id", job.IngestJobID, "error", runErr)
					errMsg := runErr.Error()
					_ = q.MarkIngestJobFailed(ctx, &db.MarkIngestJobFailedParams{ID: job.IngestJobID, LastError: &errMsg})
					noteIngestFailure(ctx, q, assetJobs, job, errMsg)
				}
			}()
		}

		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-time.After(ingestIdlePoll):
		}
	}
}

func noteIngestFailure(ctx context.Context, q *db.Queries, assetJobs bool, job *db.DequeueIngestJobRow, message string) {
	if assetJobs || job == nil || ctx.Err() != nil {
		return
	}
	if err := clipready.RecordDownloadFailed(ctx, q, job.VideoID, job.DownloadJobID, job.URL, message); err != nil {
		slog.Warn("record download failure", "ingest_job_id", job.IngestJobID, "error", err)
	}
}

func requeueInterruptedAsset(ctx context.Context, q *db.Queries, job *db.DequeueIngestJobRow) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	count, err := q.RequeueInterruptedAssetJob(cleanupCtx, &db.RequeueInterruptedAssetJobParams{
		ID: job.IngestJobID, ClaimStartedAt: job.ClaimStartedAt,
	})
	if err != nil {
		slog.Warn("release interrupted asset claim", "ingest_job_id", job.IngestJobID, "error", err)
	} else if count > 0 {
		slog.Info("asset job requeued", "ingest_job_id", job.IngestJobID, "reason", "service shutdown", "checkpoint", "preserved", "attempt_refunded", true)
	}
}
