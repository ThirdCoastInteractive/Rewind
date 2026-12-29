package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

var cleanupWake = make(chan struct{}, 1)

// CleanupWake signals that newly scheduled cleanup may be ready to process.
func CleanupWake() <-chan struct{} { return cleanupWake }

func wakeCleanup() {
	select {
	case cleanupWake <- struct{}{}:
	default:
	}
}

// PurgeDue advances durable cleanup items without holding database
// transactions during filesystem work. Older unsnapshotted deletions are
// blocked until they are restored and scheduled again.
func PurgeDue(ctx context.Context, dbc *db.DatabaseConnection, now time.Time, root string) (int, error) {
	if dbc == nil || dbc.Pool == nil {
		return 0, errors.New("database is required")
	}
	if root == "" {
		root = MediaRoot()
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return 0, err
	}
	var firstErr error
	if err := recoverCleanupPreparations(ctx, dbc, root); err != nil {
		firstErr = err
	}
	if err := QueueDueCleanup(ctx, dbc, now, root); err != nil && firstErr == nil {
		firstErr = err
	}
	q := db.New(dbc.Pool)
	done := 0
	for batch := 0; batch < 5; batch++ {
		items, err := q.StorageCleanupListItems(ctx, &db.StorageCleanupListItemsParams{MediaRoot: root, Cutoff: pgtype.Timestamptz{Time: now, Valid: true}})
		if err != nil {
			return done, err
		}
		if len(items) == 0 {
			break
		}
		for _, item := range items {
			if item == nil {
				continue
			}
			if item.State == "pending" || item.State == "retry" {
				blocked, e := q.StorageCleanupBlockUnprepared(ctx, item.ID)
				if e != nil {
					if firstErr == nil {
						firstErr = e
					}
					continue
				}
				if blocked > 0 {
					_ = q.StorageCleanupBlockParent(ctx, item.DeletionID)
					if firstErr == nil {
						firstErr = fmt.Errorf("cleanup item %s predates verified snapshots; restore and schedule it again", item.ID.String())
					}
					continue
				}
			}
			if e := RunPreparedCleanupItem(ctx, dbc, uuid.UUID(item.ID.Bytes), now); e != nil {
				if errors.Is(e, ErrCleanupBlocked) {
					_ = q.StorageCleanupBlockParent(ctx, item.DeletionID)
				}
				if firstErr == nil {
					firstErr = fmt.Errorf("cleanup item %s: %w", item.ID.String(), e)
				}
				continue
			}
			if item.State != "cancelled" {
				done++
			}
		}
	}
	parents, err := q.StorageCleanupReadyParents(ctx)
	if err != nil && firstErr == nil {
		firstErr = err
	}
	for _, id := range parents {
		if err := finalizeCleanupParent(ctx, dbc, id); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return done, firstErr
}

// A preparation lease stays held through the scheduling transaction. Once a
// crashed or failed preparer releases it, its pinned links can be discarded
// only when the original paths still refer to those same files.
func recoverCleanupPreparations(ctx context.Context, dbc *db.DatabaseConnection, root string) error {
	parents, err := db.New(dbc.Pool).StorageCleanupAbandonedPreparations(ctx)
	if err != nil {
		return err
	}
	var firstErr error
	for _, id := range parents {
		conn, e := dbc.Pool.Acquire(ctx)
		if e != nil {
			if firstErr == nil {
				firstErr = e
			}
			continue
		}
		q := db.New(conn)
		key := "preparation:" + id.String()
		locked, e := q.StorageCleanupTryLease(ctx, key)
		if e == nil && locked {
			e = recoverPreparationAtRoot(ctx, dbc, id, root)
			_, _ = q.StorageCleanupReleaseLease(context.WithoutCancel(ctx), key)
		}
		conn.Release()
		if e != nil && firstErr == nil {
			firstErr = e
		}
	}
	return firstErr
}

func recoverPreparation(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) error {
	return recoverPreparationAtRoot(ctx, dbc, id, "")
}

func recoverPreparationAtRoot(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID, root string) error {
	q := db.New(dbc.Pool)
	items, err := q.StorageCleanupItemsForDeletion(ctx, id)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item == nil {
			continue
		}
		if root != "" && item.MediaRoot != root {
			return fmt.Errorf("cleanup preparation %s belongs to a different media root", id.String())
		}
		var paths []string
		if item.SnapshotReady {
			var stamps []cleanupFileStamp
			if err := json.Unmarshal(item.Files, &stamps); err != nil {
				return err
			}
			for _, stamp := range stamps {
				paths = append(paths, stamp.Path)
			}
		} else if err := json.Unmarshal(item.Files, &paths); err != nil {
			return err
		}
		if err := releaseFailedSnapshot(item.MediaRoot, uuid.UUID(item.VideoID.Bytes), uuid.UUID(item.ID.Bytes), paths); err != nil {
			_ = q.StorageCleanupSetError(ctx, &db.StorageCleanupSetErrorParams{ID: item.ID, LastError: err.Error()})
			return fmt.Errorf("preparation %s retained for recovery: %w", id.String(), err)
		}
		if _, err := q.StorageCleanupFinishFailedItem(ctx, item.ID); err != nil {
			return err
		}
	}
	remaining, err := q.StorageCleanupFailedRemaining(ctx, id)
	if err != nil {
		return err
	}
	if remaining != 0 {
		return nil
	}
	return q.StorageCleanupFinishFailedPreparation(ctx, id)
}

func releaseFailedSnapshot(root string, video, item uuid.UUID, paths []string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	snapshot := filepath.Join(root, ".rewind-cleanup-snapshots", item.String())
	source := filepath.Join(root, video.String())
	if _, err := os.Lstat(snapshot); err == nil {
		for _, name := range paths {
			clean := filepath.Clean(name)
			if filepath.IsAbs(clean) || clean == "." || clean == ".." || !within(snapshot, filepath.Join(snapshot, clean)) {
				return errors.New("invalid failed preparation path")
			}
			pinned, e := os.Lstat(filepath.Join(snapshot, clean))
			if errors.Is(e, fs.ErrNotExist) {
				continue
			}
			if e != nil || !pinned.Mode().IsRegular() {
				return errors.New("invalid pinned file")
			}
			original, e := os.Lstat(filepath.Join(source, clean))
			if e != nil || !original.Mode().IsRegular() || !os.SameFile(original, pinned) {
				return fmt.Errorf("original source changed: %s", clean)
			}
		}
		if err := removeCleanupSnapshot(root, item, paths); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err := os.Lstat(source); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return removePreparedMarker(root, video, item)
}
