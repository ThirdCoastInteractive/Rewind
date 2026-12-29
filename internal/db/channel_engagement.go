package db

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// RefreshChannelEngagementForVideo records library totals after manual import
// and marks the rollup dirty. The expensive comment scan runs in maintenance.
func (q *Queries) RefreshChannelEngagementForVideo(ctx context.Context, videoID pgtype.UUID) error {
	if q == nil || q.db == nil || !videoID.Valid {
		return nil
	}
	return q.ChannelEngagementRefreshChannelEngagementForVideo(ctx, videoID)
}

// RefreshOldestChannelEngagement processes only dirty rollups marked by a manual import.
// Maintenance bounds the batch, and an advisory lock prevents concurrent scans.
func (q *Queries) RefreshOldestChannelEngagement(ctx context.Context, limit int32) error {
	if q == nil || q.db == nil {
		return nil
	}
	if limit <= 0 {
		limit = 1
	}
	_, err := q.ChannelEngagementRefreshOldestChannelEngagement(ctx, limit)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return err
}
