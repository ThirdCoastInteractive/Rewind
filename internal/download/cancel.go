package download

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
)

var (
	ErrDownloadJobNotFound   = errors.New("download job not found")
	ErrDownloadJobForbidden  = errors.New("not allowed to cancel this download job")
	ErrDownloadJobNotRunning = errors.New("download job is not queued or processing")
	ErrDownloadJobKeep       = errors.New("download is in stop-and-keep mode; cancel it through the separate finish flow")
	ErrDownloadCancelled     = errors.New("download job cancelled")
)

// CancelJob records a durable cancellation request for an owned job or an admin.
// It returns true only when this call performed the queued/processing transition.
func CancelJob(ctx context.Context, q *db.Queries, id, userID pgtype.UUID, isAdmin bool) (bool, error) {
	if q == nil {
		return false, errors.New("database is required")
	}
	job, err := q.GetDownloadJobByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrDownloadJobNotFound
		}
		return false, err
	}
	if !isAdmin && (!userID.Valid || job.ArchivedBy != userID) {
		return false, ErrDownloadJobForbidden
	}
	if job.Status == db.JobStatusCancelled {
		return false, nil
	}
	if job.FinishPartial {
		return false, ErrDownloadJobKeep
	}
	rows, err := q.RequestDownloadCancellation(ctx, id)
	if err != nil {
		return false, err
	}
	if rows == 1 {
		// The row read above can race with a worker claim. Re-read the durable
		// transition result; only a queued cancellation has no active writer.
		cancelled, readErr := q.GetDownloadJobByID(ctx, id)
		if readErr != nil {
			return true, readErr
		}
		if !cancelled.CancelledWorkerActive {
			if cleanupErr := cleanupCancelledSpool(ctx, q, spoolRootFromEnv(), id); cleanupErr != nil {
				markCancelledSpoolRetained(ctx, q, id, "Cancelled; temporary spool retained because cleanup failed: "+cleanupErr.Error())
				return true, fmt.Errorf("cancellation recorded; spool cleanup retained for safety: %w", cleanupErr)
			}
		}
		return true, nil
	}
	// A concurrent success/failure/cancel can win the status transition.
	job, err = q.GetDownloadJobByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrDownloadJobNotFound
		}
		return false, err
	}
	if job.Status == db.JobStatusCancelled {
		return false, nil
	}
	if job.FinishPartial {
		return false, ErrDownloadJobKeep
	}
	return false, fmt.Errorf("%w: %s", ErrDownloadJobNotRunning, job.Status)
}

func spoolRootFromEnv() string {
	if root := os.Getenv("SPOOL_DIR"); root != "" {
		return root
	}
	return defaultSpoolDir
}

func cleanupCancelledSpool(ctx context.Context, q *db.Queries, spoolRoot string, id pgtype.UUID) error {
	if err := removeDownloadJobSpool(spoolRoot, id); err != nil {
		return err
	}
	return q.MarkCancelledDownloadSpoolCleaned(ctx, id)
}

func cleanupCancelledDownloadSpools(ctx context.Context, q *db.Queries, spoolRoot string) {
	rows, err := q.ListCancelledDownloadsForCleanup(ctx)
	if err != nil {
		return
	}
	for _, row := range rows {
		if row.CancelledWorkerActive && (row.ProcessPid == nil || *row.ProcessPid <= 0 || downloadProcessAlive(*row.ProcessPid) || downloadProcessGroupAlive(*row.ProcessPid)) {
			markCancelledSpoolRetained(ctx, q, row.ID, "Cancelled; temporary spool retained because downloader PID or process group may still be writing")
			continue
		}
		if err := cleanupCancelledSpool(ctx, q, spoolRoot, row.ID); err != nil {
			markCancelledSpoolRetained(ctx, q, row.ID, "Cancelled; temporary spool retained because cleanup failed: "+err.Error())
		}
	}
}

// Retry a bounded batch periodically so transient filesystem failures and
// canceled rows beyond the startup batch are eventually reconciled.
func cancelledDownloadCleanupLoop(ctx context.Context, q *db.Queries, spoolRoot string) {
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cleanupCancelledDownloadSpools(ctx, q, spoolRoot)
		}
	}
}

func markCancelledSpoolRetained(ctx context.Context, q *db.Queries, id pgtype.UUID, reason string) {
	if len(reason) > 2000 {
		reason = reason[:2000]
	}
	_ = q.MarkCancelledDownloadSpoolRetained(ctx, &db.MarkCancelledDownloadSpoolRetainedParams{ID: id, Reason: &reason})
}

func watchDownloadCancellation(ctx context.Context, q *db.Queries, id pgtype.UUID, cancel context.CancelFunc) {
	wake, unsubscribe := events.Default.Subscribe("download_job_cancelled")
	defer unsubscribe()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		status, err := q.GetDownloadJobStatus(ctx, id)
		if err == nil && status == db.JobStatusCancelled {
			cancel()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
			continue
		case <-ticker.C:
		}
	}
}

func runWithDownloadCancellation(ctx context.Context, q *db.Queries, id pgtype.UUID, run func(context.Context) error) error {
	jobCtx, cancel := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		watchDownloadCancellation(jobCtx, q, id, cancel)
	}()
	err := run(jobCtx)
	cancel()
	<-watchDone
	return err
}

func downloadJobCancelled(ctx context.Context, q *db.Queries, id pgtype.UUID) bool {
	status, err := q.GetDownloadJobStatus(ctx, id)
	return err == nil && status == db.JobStatusCancelled
}

func markDownloadSucceeded(ctx context.Context, q *db.Queries, params *db.MarkDownloadJobSucceededParams) error {
	rows, err := q.MarkDownloadJobSucceeded(ctx, params)
	if err != nil {
		return err
	}
	if rows == 1 {
		return nil
	}
	checkCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	status, statusErr := q.GetDownloadJobStatus(checkCtx, params.ID)
	if statusErr == nil && status == db.JobStatusCancelled {
		return ErrDownloadCancelled
	}
	return errors.New("download job stopped before completion could be recorded")
}

func removeDownloadJobSpool(spoolRoot string, id pgtype.UUID) error {
	jobID := id.String()
	if !id.Valid || jobID == "" || filepath.Base(jobID) != jobID {
		return errors.New("invalid download job id")
	}
	root, err := filepath.EvalSymlinks(spoolRoot)
	if err != nil {
		return fmt.Errorf("resolve spool root: %w", err)
	}
	downloads := filepath.Join(root, "downloads")
	resolvedDownloads, err := filepath.EvalSymlinks(downloads)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("resolve download spool: %w", err)
	}
	if filepath.Clean(downloads) != filepath.Clean(resolvedDownloads) {
		return errors.New("download spool root must not traverse symlinks")
	}
	jobDir := filepath.Join(downloads, jobID)
	info, err := os.Lstat(jobDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect job spool: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("job spool must be a real directory")
	}
	resolvedJobDir, err := filepath.EvalSymlinks(jobDir)
	if err != nil || filepath.Clean(resolvedJobDir) != filepath.Clean(jobDir) {
		return errors.New("job spool path is not canonical")
	}
	if filepath.Dir(resolvedJobDir) != filepath.Clean(downloads) || filepath.Base(resolvedJobDir) != jobID {
		return errors.New("job spool is outside its owned download directory")
	}
	if err := os.RemoveAll(resolvedJobDir); err != nil {
		return fmt.Errorf("remove job spool: %w", err)
	}
	return nil
}
