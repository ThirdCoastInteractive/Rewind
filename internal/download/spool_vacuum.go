package download

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const downloadSpoolRetention = 24 * time.Hour

func downloadSpoolVacuumLoop(ctx context.Context, dbc *db.DatabaseConnection, spoolRoot string) {
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			vacuumDownloadSpool(ctx, dbc, spoolRoot, time.Now().Add(-downloadSpoolRetention))
			timer.Reset(time.Hour)
		}
	}
}

func vacuumDownloadSpool(ctx context.Context, dbc *db.DatabaseConnection, spoolRoot string, cutoff time.Time) {
	if _, local := plugin.LocalRoot(); !local {
		return
	}
	downloads := filepath.Join(spoolRoot, "downloads")
	entries, err := os.ReadDir(downloads)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("could not scan download spool", "error", err)
		}
		return
	}
	removed := 0
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		var id pgtype.UUID
		if !entry.IsDir() || id.Scan(entry.Name()) != nil || id.String() != entry.Name() {
			continue
		}
		if ok, err := vacuumArchivedDownload(ctx, dbc, spoolRoot, id, cutoff); err != nil {
			slog.Warn("could not vacuum download spool", "job_id", id.String(), "error", err)
		} else if ok {
			removed++
		}
	}
	if removed > 0 {
		slog.Info("vacuumed archived download spool directories", "removed", removed)
	}
}

func vacuumArchivedDownload(ctx context.Context, dbc *db.DatabaseConnection, spoolRoot string, id pgtype.UUID, cutoff time.Time) (bool, error) {
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return false, err
	}
	// Keep the job locked during removal so retry cannot recreate this directory.
	defer tx.Rollback(context.Background())
	row, err := q.LockArchivedDownloadSpool(ctx, &db.LockArchivedDownloadSpoolParams{
		ID: id, Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if row.SpoolDir == nil || filepath.Clean(*row.SpoolDir) != filepath.Join(spoolRoot, "downloads", id.String()) || row.VideoPath == nil {
		return false, nil
	}
	master, ok := plugin.LocalMaster(row.VideoID.String())
	if !ok || filepath.Clean(*row.VideoPath) != filepath.Clean(master) || !archivedMasterOutsideSpool(spoolRoot, master) {
		return false, nil
	}
	// A previous ingest can succeed after moving only the sidecar.
	// Keep outstanding segment receipts and their raw source recoverable.
	if hasCaptureReceipt(*row.SpoolDir) {
		return false, nil
	}
	if err := removeDownloadJobSpool(spoolRoot, id); err != nil {
		return false, err
	}
	return true, nil
}

func archivedMasterOutsideSpool(spoolRoot, master string) bool {
	root, err := filepath.EvalSymlinks(spoolRoot)
	if err != nil {
		return false
	}
	path, err := filepath.EvalSymlinks(master)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsLocal(rel) {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func hasCaptureReceipt(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, "rewind-segment-capture.receipt"))
	return !os.IsNotExist(err)
}
