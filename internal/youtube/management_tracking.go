package youtube

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
)

// UpdateTrackedVideoVisibility keeps Rewind's upload record aligned after a
// successful remote YouTube status update. Untracked videos are valid.
func UpdateTrackedVideoVisibility(ctx context.Context, q *db.Queries, youtubeVideoID, privacy, publishAt string) error {
	if q == nil {
		return fmt.Errorf("database is required")
	}
	if youtubeVideoID == "" || (privacy != "private" && privacy != "unlisted" && privacy != "public") {
		return fmt.Errorf("invalid YouTube upload tracking update")
	}
	var scheduled pgtype.Timestamptz
	if publishAt != "" {
		parsed, err := time.Parse(time.RFC3339, publishAt)
		if err != nil || privacy != "private" {
			return fmt.Errorf("invalid scheduled YouTube visibility")
		}
		scheduled = pgtype.Timestamptz{Time: parsed.UTC(), Valid: true}
	}
	rows, err := q.UpdateYouTubeUploadVisibility(ctx, &db.UpdateYouTubeUploadVisibilityParams{
		Privacy: privacy, ScheduledPublishAt: scheduled, YoutubeVideoID: youtubeVideoID,
	})
	if err != nil {
		return fmt.Errorf("YouTube changed but local upload tracking could not be updated: %w", err)
	}
	if rows > 0 {
		events.Default.Notify("youtube_uploads_changed")
	}
	return nil
}

// UpdateTrackedVideoDeleted marks a tracked upload deleted after YouTube confirms deletion.
func UpdateTrackedVideoDeleted(ctx context.Context, q *db.Queries, youtubeVideoID string) error {
	youtubeVideoID = strings.TrimSpace(youtubeVideoID)
	if q == nil {
		return fmt.Errorf("YouTube video was deleted, but local upload tracking could not be updated: database is required")
	}
	if youtubeVideoID == "" {
		return fmt.Errorf("YouTube video id is required")
	}
	rows, err := q.MarkYouTubeUploadDeleted(ctx, youtubeVideoID)
	if err != nil {
		return fmt.Errorf("YouTube video was deleted, but local upload tracking could not be updated: %w", err)
	}
	if rows > 0 {
		events.Default.Notify("youtube_uploads_changed")
	}
	return nil
}
