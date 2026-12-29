package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// ErrCleanupBlocked indicates that a requested purge cannot be claimed safely.
var ErrCleanupBlocked = errors.New("cleanup is blocked by protection or active references")

// CleanupClaim identifies a video claimed by an individual durable cleanup item.
type CleanupClaim struct {
	ItemID, DeletionID, VideoID uuid.UUID
	MediaRoot                   string
}

// ClaimCleanupItem rechecks the video's protections and references in a short
// transaction and records the claim before any filesystem operation.
func ClaimCleanupItem(ctx context.Context, dbc *db.DatabaseConnection, itemID uuid.UUID, cutoff time.Time) (CleanupClaim, error) {
	var result CleanupClaim
	if dbc == nil || dbc.Pool == nil {
		return result, errors.New("database is required")
	}
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	item, err := q.StorageCleanupLockItem(ctx, pgtype.UUID{Bytes: itemID, Valid: true})
	if err != nil {
		return result, err
	}
	if item.State != "pending" && item.State != "retry" {
		return result, fmt.Errorf("cleanup item is %s", item.State)
	}
	if !item.SnapshotReady {
		return result, errors.New("cleanup item has no verified source snapshot")
	}
	deletion, err := q.StorageCleanupLockDeletion(ctx, item.DeletionID)
	if err != nil {
		return result, err
	}
	if deletion.Status != "pending" && deletion.Status != "retry" && deletion.Status != "blocked" && deletion.Status != "purging" {
		return result, fmt.Errorf("deletion is %s", deletion.Status)
	}
	channel, err := q.StorageCleanupVideoChannel(ctx, item.VideoID)
	if err != nil {
		return result, err
	}
	if channel.Valid {
		protected, err := q.StorageCleanupLockChannel(ctx, channel)
		if err != nil {
			return result, err
		}
		if protected && !deletion.Confirmed {
			return result, ErrCleanupBlocked
		}
	}
	if deletion.TargetKind == "video" && deletion.TargetID != item.VideoID {
		return result, errors.New("cleanup item does not belong to deletion")
	}
	if deletion.TargetKind == "channel" && (!channel.Valid || deletion.TargetID != channel) {
		return result, errors.New("cleanup item does not belong to channel")
	}
	if deletion.TargetKind != "video" && deletion.TargetKind != "channel" {
		return result, errors.New("invalid deletion kind")
	}
	video, err := q.StorageCleanupLockVideo(ctx, &db.StorageCleanupLockVideoParams{ID: item.VideoID, Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true}})
	if err != nil {
		return result, err
	}
	if video.ChannelRowID != channel {
		return result, errors.New("video channel changed during cleanup claim")
	}
	if video.StoragePurgeClaimedAt.Valid || (video.Protected && !deletion.Confirmed) {
		return result, ErrCleanupBlocked
	}
	// The media lookup also checks protection inherited from other channels
	// with the same uploader, as the existing deletion planner does.
	rows, err := loadMediaRows(ctx, tx, Video, uuid.UUID(item.VideoID.Bytes), true)
	if err != nil {
		return result, err
	}
	if len(rows) != 1 {
		return result, ErrCleanupBlocked
	}
	if err := q.StorageCleanupLockUploader(ctx, rows[0].uploader); err != nil {
		return result, err
	}
	rows, err = loadMediaRows(ctx, tx, Video, uuid.UUID(item.VideoID.Bytes), true)
	if err != nil {
		return result, err
	}
	if len(rows) != 1 || (!deletion.Confirmed && (rows[0].protected || rows[0].channelProtected)) {
		return result, ErrCleanupBlocked
	}
	blockers, err := blockersForVideo(ctx, tx, item.VideoID.String())
	if err != nil {
		return result, err
	}
	blockers = withoutClipBlockers(blockers)
	if len(blockers) != 0 {
		return result, fmt.Errorf("%w: %s %s", ErrCleanupBlocked, blockers[0].Kind, blockers[0].ID)
	}
	unguarded, err := q.StorageCleanupUnguardedReferences(ctx)
	if err != nil {
		return result, err
	}
	if len(unguarded) != 0 {
		return result, fmt.Errorf("%w: unguarded source reference %s.%s", ErrCleanupBlocked, unguarded[0].TableName, unguarded[0].ColumnName)
	}
	if deletion.TargetKind == "channel" {
		channelState, err := q.StorageCleanupLockEligibleChannel(ctx, &db.StorageCleanupLockEligibleChannelParams{ID: deletion.TargetID, Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true}})
		if err != nil {
			return result, err
		}
		if channelState.Protected && !deletion.Confirmed {
			return result, ErrCleanupBlocked
		}
		live, err := q.StorageCleanupLiveChannelVideos(ctx, &db.StorageCleanupLiveChannelVideosParams{ChannelID: deletion.TargetID, Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true}})
		if err != nil {
			return result, err
		}
		if live != 0 {
			return result, fmt.Errorf("%w: channel has live or not-yet-due videos", ErrCleanupBlocked)
		}
		if !channelState.StoragePurgeClaimedAt.Valid {
			blocked, err := q.StorageCleanupChannelHasBlockers(ctx, deletion.TargetID)
			if err != nil {
				return result, err
			}
			if blocked {
				return result, fmt.Errorf("%w: channel has protected or referenced footage", ErrCleanupBlocked)
			}
		}
		if err := q.StorageCleanupMarkChannel(ctx, deletion.TargetID); err != nil {
			return result, err
		}
	}
	n, err := q.StorageCleanupMarkClaimed(ctx, item.VideoID)
	if err != nil {
		return result, err
	}
	if n != 1 {
		return result, ErrCleanupBlocked
	}
	n, err = q.StorageCleanupMarkItemClaimed(ctx, item.ID)
	if err != nil {
		return result, err
	}
	if n != 1 {
		return result, pgx.ErrNoRows
	}
	if err := q.StorageCleanupMarkDeletionClaimed(ctx, item.DeletionID); err != nil {
		return result, err
	}
	if err := tx.Commit(ctx); err != nil {
		return result, err
	}
	return CleanupClaim{ItemID: uuid.UUID(item.ID.Bytes), DeletionID: uuid.UUID(item.DeletionID.Bytes), VideoID: uuid.UUID(item.VideoID.Bytes), MediaRoot: item.MediaRoot}, nil
}
