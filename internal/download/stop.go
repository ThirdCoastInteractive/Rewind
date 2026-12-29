package download

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
)

// interruptDownload sends SIGINT. yt-dlp treats that as a finished live capture:
// it asks ffmpeg to quit, remuxes the file it has, and exits 0. SIGTERM skips
// that path and the running job is only marked failed.
func interruptDownload(pid int) {
	if pid <= 0 {
		return
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		slog.Warn("find download process", "pid", pid, "error", err)
		return
	}
	if err := proc.Signal(syscall.SIGINT); err != nil {
		slog.Warn("interrupt download", "pid", pid, "error", err)
		return
	}
	slog.Info("interrupted download to keep captured media", "pid", pid)
}

// watchFinishRequest signals each new yt-dlp pid once while finish_partial is set.
// One job can run a short probe and then the capture; signaling only the first
// pid would leave the capture running.
func watchFinishRequest(ctx context.Context, q *db.Queries, id pgtype.UUID, currentPID func() int) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	signaled := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			job, err := q.GetDownloadJobByID(ctx, id)
			if err != nil || job == nil || !job.FinishPartial {
				continue
			}
			pid := currentPID()
			if pid <= 0 || pid == signaled {
				continue
			}
			interruptDownload(pid)
			signaled = pid
		}
	}
}

func downloadFinishRequested(ctx context.Context, q *db.Queries, id pgtype.UUID) bool {
	job, err := q.GetDownloadJobByID(ctx, id)
	return err == nil && job != nil && job.FinishPartial
}

func partialFinishLoop(ctx context.Context, q *db.Queries, spoolDir string) {
	archiveOrphans := func() {
		for {
			if ctx.Err() != nil {
				return
			}
			job, err := q.ClaimPartialFinish(ctx)
			if err != nil {
				if !errors.Is(err, pgx.ErrNoRows) {
					slog.Error("claim kept download", "error", err)
				}
				return
			}
			if err := archiveKeptDownload(ctx, q, spoolDir, job); err != nil {
				slog.Error("archive kept download", "job_id", uuidString(job.ID), "error", err)
				msg := err.Error()
				if rows, markErr := q.MarkDownloadJobFailed(ctx, &db.MarkDownloadJobFailedParams{ID: job.ID, LastError: &msg}); markErr == nil && rows == 1 {
					noteDownloadFailed(ctx, q, job, msg)
				}
			}
		}
	}

	archiveOrphans()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			archiveOrphans()
		}
	}
}

func archiveKeptDownload(ctx context.Context, q *db.Queries, spoolRoot string, job *db.DownloadJob) error {
	dir := keptSpoolDir(spoolRoot, job)
	if err := prepareKeptSpool(ctx, dir); err != nil {
		return err
	}
	info, err := firstInfoJSON(dir)
	if err != nil {
		return err
	}
	if err := markDownloadSucceeded(ctx, q, &db.MarkDownloadJobSucceededParams{
		ID:           job.ID,
		SpoolDir:     &dir,
		InfoJsonPath: &info,
	}); err != nil {
		return err
	}
	_, err = ingest.EnqueueForDownload(ctx, q, job)
	return err
}

func keptSpoolDir(spoolRoot string, job *db.DownloadJob) string {
	if job != nil && job.SpoolDir != nil && strings.TrimSpace(*job.SpoolDir) != "" {
		return *job.SpoolDir
	}
	id := ""
	if job != nil {
		id = uuidString(job.ID)
	}
	return filepath.Join(spoolRoot, "downloads", id)
}
