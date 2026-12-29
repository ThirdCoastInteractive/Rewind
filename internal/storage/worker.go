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
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// RunPreparedCleanupItem advances one durably snapshotted item. It uses a
// session lease rather than a database transaction while working with files.
func RunPreparedCleanupItem(ctx context.Context, dbc *db.DatabaseConnection, itemID uuid.UUID, cutoff time.Time) (err error) {
	if dbc == nil || dbc.Pool == nil {
		return errors.New("database is required")
	}
	conn, err := dbc.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	q := db.New(conn)
	acquired, err := q.StorageCleanupTryLease(ctx, itemID.String())
	if err != nil {
		return err
	}
	if !acquired {
		return errors.New("cleanup item is already being processed")
	}
	defer func() { _, _ = q.StorageCleanupReleaseLease(context.WithoutCancel(ctx), itemID.String()) }()
	id := pgtype.UUID{Bytes: itemID, Valid: true}
	defer func() {
		if err != nil {
			_ = q.StorageCleanupSetError(context.WithoutCancel(ctx), &db.StorageCleanupSetErrorParams{ID: id, LastError: err.Error()})
		}
	}()
	item, err := q.StorageCleanupGetItem(ctx, id)
	if err != nil {
		return err
	}
	if item.State == "cancelled" && !item.SnapshotReady {
		_, err = q.StorageCleanupMarkCancelledComplete(ctx, id)
		return err
	}
	if !item.SnapshotReady {
		return errors.New("cleanup item has no verified source snapshot")
	}
	var stamps []cleanupFileStamp
	if err = json.Unmarshal(item.Files, &stamps); err != nil {
		return fmt.Errorf("invalid cleanup snapshot: %w", err)
	}
	if stamps == nil {
		return errors.New("cleanup snapshot is missing")
	}
	paths := make([]string, 0, len(stamps))
	for _, stamp := range stamps {
		paths = append(paths, stamp.Path)
	}
	if item.State == "cancelled" {
		if item.SourcePresent {
			if err = verifyCleanupSource(item.MediaRoot, uuid.UUID(item.VideoID.Bytes), itemID, stamps); err != nil {
				return err
			}
		}
		if err = removeCleanupSnapshot(item.MediaRoot, itemID, paths); err != nil {
			return err
		}
		if item.SourcePresent {
			if err = removePreparedMarker(item.MediaRoot, uuid.UUID(item.VideoID.Bytes), itemID); err != nil {
				return err
			}
		}
		_, err = q.StorageCleanupMarkCancelledComplete(ctx, id)
		return err
	}
	if item.State == "pending" || item.State == "retry" {
		if _, err = ClaimCleanupItem(ctx, dbc, itemID, cutoff); err != nil {
			return err
		}
		item, err = q.StorageCleanupGetItem(ctx, id)
		if err != nil {
			return err
		}
	}
	if item.State == "claimed" {
		if !item.SourcePresent {
			if len(stamps) != 0 {
				return errors.New("missing source has a nonempty cleanup manifest")
			}
			if _, statErr := os.Lstat(filepath.Join(item.MediaRoot, uuid.UUID(item.VideoID.Bytes).String())); !errors.Is(statErr, fs.ErrNotExist) {
				return errors.New("a source directory appeared after cleanup was scheduled")
			}
			changed, e := q.StorageCleanupMarkQuarantined(ctx, &db.StorageCleanupMarkQuarantinedParams{ID: id, QuarantinePath: "missing"})
			if e != nil {
				return e
			}
			if changed != 1 {
				return errors.New("cleanup item changed while recording absent source")
			}
			item, err = q.StorageCleanupGetItem(ctx, id)
			if err != nil {
				return err
			}
		} else {
			quarantinePath := filepath.Join(item.MediaRoot, ".rewind-cleanup", itemID.String())
			if _, statErr := os.Lstat(quarantinePath); errors.Is(statErr, fs.ErrNotExist) {
				if err = verifyCleanupSource(item.MediaRoot, uuid.UUID(item.VideoID.Bytes), itemID, stamps); err != nil {
					return err
				}
			} else if statErr != nil {
				return statErr
			}
			var quarantine string
			quarantine, err = cleanupDirectory(item.MediaRoot, uuid.UUID(item.VideoID.Bytes), itemID)
			if err != nil {
				return err
			}
			var changed int64
			changed, err = q.StorageCleanupMarkQuarantined(ctx, &db.StorageCleanupMarkQuarantinedParams{ID: id, QuarantinePath: quarantine})
			if err != nil {
				return err
			}
			if changed != 1 {
				return errors.New("cleanup item changed while quarantining")
			}
			item, err = q.StorageCleanupGetItem(ctx, id)
			if err != nil {
				return err
			}
		}
	}
	if item.State == "quarantined" {
		// A writer must not recreate the original directory while the claim is
		// active. Never discard its database location as part of this cleanup.
		if _, statErr := os.Lstat(filepath.Join(item.MediaRoot, uuid.UUID(item.VideoID.Bytes).String())); !errors.Is(statErr, fs.ErrNotExist) {
			return errors.New("a source directory appeared after cleanup was claimed")
		}
		if !item.SourcePresent {
			if item.QuarantinePath != "missing" || len(stamps) != 0 {
				return errors.New("invalid absent-source cleanup state")
			}
		} else {
			if err = verifyCleanupStamps(item.MediaRoot, item.QuarantinePath, itemID, stamps); err != nil {
				return err
			}
			if err = parkUnlistedFiles(item.MediaRoot, itemID, paths); err != nil {
				return err
			}
			if err = removeQuarantined(item.MediaRoot, itemID, paths); err != nil {
				return err
			}
		}
		err = withTx(ctx, dbc.Pool, func(tx pgx.Tx) error {
			queries := db.New(tx)
			current, e := queries.StorageCleanupLockItem(ctx, id)
			if e != nil {
				return e
			}
			if current.State != "quarantined" {
				return errors.New("cleanup item changed before finalization")
			}
			parent, e := queries.StorageCleanupLockDeletion(ctx, current.DeletionID)
			if e != nil {
				return e
			}
			if _, e = queries.StorageCleanupLockClaimedVideo(ctx, current.VideoID); e != nil {
				return e
			}
			blockers, e := blockersForVideo(ctx, tx, current.VideoID.String())
			if e != nil {
				return e
			}
			blockers = withoutClipBlockers(blockers)
			if len(blockers) > 0 {
				return fmt.Errorf("%w: %s %s", ErrCleanupBlocked, blockers[0].Kind, blockers[0].ID)
			}
			if e = queries.StorageCleanupAuthorizeFinalize(ctx); e != nil {
				return e
			}
			if parent.CleanupKind == "media_release" {
				videoPath, e := queries.StorageCleanupVideoPaths(ctx, current.VideoID)
				if e != nil {
					return e
				}
				clearSource, clearGenerated := manifestClears(current.VideoID.String(), videoPath, paths)
				changed, e := queries.StorageCleanupFinalizeChosen(ctx, &db.StorageCleanupFinalizeChosenParams{
					ClearSource:    clearSource,
					ClearGenerated: clearGenerated,
					ID:             current.VideoID,
				})
				if e != nil {
					return e
				}
				if changed != 1 {
					return errors.New("claimed media could not be released")
				}
			} else if parent.CleanupKind == "delete" {
				if e = queries.DeleteClipsByVideo(ctx, current.VideoID); e != nil {
					return e
				}
				if e = deleteVideoRow(ctx, tx, uuid.UUID(current.VideoID.Bytes)); e != nil {
					return e
				}
			} else {
				return errors.New("unknown cleanup kind")
			}
			changed, e := queries.StorageCleanupMarkCommitted(ctx, id)
			if e != nil {
				return e
			}
			if changed != 1 {
				return errors.New("cleanup item could not be committed")
			}
			return nil
		})
		if err != nil {
			return err
		}
		item, err = q.StorageCleanupGetItem(ctx, id)
		if err != nil {
			return err
		}
	}
	if item.State == "committed" {
		if err = restoreParkedFiles(item.MediaRoot, uuid.UUID(item.VideoID.Bytes), itemID); err != nil {
			return err
		}
		if err = removeCleanupSnapshot(item.MediaRoot, itemID, paths); err != nil {
			return err
		}
		if item.SourcePresent {
			if err = removeCleanupMarker(item.MediaRoot, itemID); err != nil {
				return err
			}
		}
		changed, e := q.StorageCleanupMarkComplete(ctx, id)
		if e != nil {
			return e
		}
		if changed != 1 {
			return errors.New("cleanup item changed before completion")
		}
		return finalizeCleanupParent(ctx, dbc, item.DeletionID)
	}
	if item.State == "complete" {
		return finalizeCleanupParent(ctx, dbc, item.DeletionID)
	}
	return fmt.Errorf("cleanup item is %s", item.State)
}

func finalizeCleanupParent(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID) error {
	return withTx(ctx, dbc.Pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		parent, err := q.StorageCleanupLockDeletion(ctx, id)
		if err != nil {
			return err
		}
		if parent.Status == "purged" || parent.Status == "released" {
			return nil
		}
		if parent.Status != "purging" {
			return nil
		}
		remaining, err := q.StorageCleanupRemaining(ctx, id)
		if err != nil {
			return err
		}
		if remaining != 0 {
			return nil
		}
		if parent.TargetKind == "channel" {
			deleted, err := q.StorageCleanupDeleteClaimedChannel(ctx, parent.TargetID)
			if err != nil {
				return err
			}
			if deleted != 1 {
				return errors.New("channel still has videos or is no longer claimed")
			}
		}
		return q.StorageCleanupMarkParentComplete(ctx, id)
	})
}
