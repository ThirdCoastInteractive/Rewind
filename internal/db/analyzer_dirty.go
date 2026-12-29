package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
)

// TouchChannelAnalyzer marks an existing analyzer row dirty, at most once a
// minute. A channel the analyzer page has not inserted is a no-op: metadata
// refresh must not create rollup rows for the whole archive.
func (q *Queries) TouchChannelAnalyzer(ctx context.Context, channelID pgtype.UUID) error {
	if q == nil || q.db == nil || !channelID.Valid {
		return nil
	}
	return q.AnalyzerDirtyTouchChannelAnalyzer(ctx, channelID)
}

// SetVideoAvailability records a classified yt-dlp availability. Empty state
// is a no-op so a timeout cannot clear a previous missing or private value.
func (q *Queries) SetVideoAvailability(ctx context.Context, videoID pgtype.UUID, state string) error {
	if q == nil || q.db == nil || !videoID.Valid || state == "" {
		return nil
	}
	switch state {
	case "public", "unlisted", "members_only", "private", "deleted", "missing", "unknown":
	default:
		return fmt.Errorf("set video availability: %q", state)
	}
	return q.AnalyzerDirtySetVideoAvailability(ctx, &AnalyzerDirtySetVideoAvailabilityParams{
		ID:           videoID,
		Availability: state,
	})
}
