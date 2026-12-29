package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// QueueDueCleanup fans eligible deletions out into durable per-video items.
// A channel is locked and checked for live children before it is claimed.
func QueueDueCleanup(ctx context.Context, dbc *db.DatabaseConnection, cutoff time.Time, root string) error {
	if dbc == nil || dbc.Pool == nil {
		return errors.New("database is required")
	}
	if root == "" {
		root = MediaRoot()
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	when := pgtype.Timestamptz{Time: cutoff, Valid: true}
	rows, err := db.New(dbc.Pool).StorageCleanupDueDeletions(ctx, when)
	if err != nil {
		return err
	}
	var firstErr error
	for _, candidate := range rows {
		if candidate == nil {
			continue
		}
		err := withTx(ctx, dbc.Pool, func(tx pgx.Tx) error {
			q := db.New(tx)
			parent, err := q.StorageCleanupLockDeletion(ctx, candidate.ID)
			if err != nil {
				return err
			}
			if parent.Status != "pending" && parent.Status != "retry" && parent.Status != "blocked" && parent.Status != "purging" {
				return nil
			}
			switch parent.TargetKind {
			case "video":
				return q.StorageCleanupQueueVideo(ctx, &db.StorageCleanupQueueVideoParams{DeletionID: parent.ID, VideoID: parent.TargetID, MediaRoot: root})
			case "channel":
				channel, err := q.StorageCleanupLockEligibleChannel(ctx, &db.StorageCleanupLockEligibleChannelParams{ID: parent.TargetID, Cutoff: when})
				if err != nil {
					return err
				}
				if channel.Protected {
					return ErrCleanupBlocked
				}
				if !channel.StoragePurgeClaimedAt.Valid {
					blocked, err := q.StorageCleanupChannelHasBlockers(ctx, parent.TargetID)
					if err != nil {
						return err
					}
					if blocked {
						return fmt.Errorf("%w: channel has protected or referenced footage", ErrCleanupBlocked)
					}
				}
				live, err := q.StorageCleanupLiveChannelVideos(ctx, &db.StorageCleanupLiveChannelVideosParams{ChannelID: parent.TargetID, Cutoff: when})
				if err != nil {
					return err
				}
				if live != 0 {
					return fmt.Errorf("%w: channel has live or not-yet-due videos", ErrCleanupBlocked)
				}
				if err := q.StorageCleanupQueueChannel(ctx, &db.StorageCleanupQueueChannelParams{DeletionID: parent.ID, ChannelID: parent.TargetID, MediaRoot: root, Cutoff: when}); err != nil {
					return err
				}
				remaining, err := q.StorageCleanupRemaining(ctx, parent.ID)
				if err != nil {
					return err
				}
				if remaining == 0 {
					if err := q.StorageCleanupMarkChannel(ctx, parent.TargetID); err != nil {
						return err
					}
					deleted, err := q.StorageCleanupDeleteClaimedChannel(ctx, parent.TargetID)
					if err != nil {
						return err
					}
					if deleted != 1 {
						return errors.New("channel still has videos")
					}
					return q.StorageCleanupMarkParentComplete(ctx, parent.ID)
				}
				return nil
			default:
				return errors.New("invalid deletion kind")
			}
		})
		if err != nil {
			// Queue checks can fail before an individual item is claimed (for
			// example, when one video in a channel is protected). Persist that
			// reason so the storage page explains why the job is waiting.
			q := db.New(dbc.Pool)
			if recordErr := q.StorageCleanupRecordQueueError(ctx, &db.StorageCleanupRecordQueueErrorParams{DeletionID: candidate.ID, LastError: err.Error()}); recordErr != nil && firstErr == nil {
				firstErr = recordErr
			}
			if errors.Is(err, ErrCleanupBlocked) {
				if recordErr := q.StorageCleanupBlockParent(ctx, candidate.ID); recordErr != nil && firstErr == nil {
					firstErr = recordErr
				}
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("queue deletion %s: %w", candidate.ID.String(), err)
			}
		}
	}
	return firstErr
}
