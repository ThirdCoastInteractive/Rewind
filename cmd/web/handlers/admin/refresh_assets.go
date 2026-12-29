package admin

import (
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

// HandleAdminRefreshAssets serves POST /admin/refresh-assets, queueing asset regeneration jobs for all videos.
func HandleAdminRefreshAssets(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		slog.Info("Admin triggered bulk asset regeneration")

		q := dbc.Queries(c.Request().Context())

		// Get all videos that have a video_path (can regenerate)
		videos, err := q.ListVideosForAssetCatchup(c.Request().Context(), &db.ListVideosForAssetCatchupParams{
			PriorityCreatorIds: runtimecfg.PriorityCreatorIDs(c.Request().Context()),
			RowLimit:           10000,
		})
		if err != nil {
			slog.Error("failed to list videos for bulk regeneration", "error", err)
			return assetHealthResult(c, dbc, "error", "Failed to start bulk regeneration")
		}

		// Queue regeneration jobs for all videos
		queuedCount := 0
		for _, video := range videos {
			if video.VideoPath == nil || *video.VideoPath == "" {
				continue
			}

			var videoUUID pgtype.UUID
			if err := videoUUID.Scan(video.ID); err != nil {
				slog.Warn("invalid video ID", "video_id", video.ID, "error", err)
				continue
			}

			if _, err := q.EnqueueAssetRegenerationJob(c.Request().Context(), &db.EnqueueAssetRegenerationJobParams{VideoID: videoUUID}); err != nil {
				slog.Warn("failed to enqueue regeneration job", "video_id", video.ID, "error", err)
				continue
			}
			queuedCount++
		}

		slog.Info("bulk asset regeneration queued", "videos", queuedCount)
		return assetHealthResult(c, dbc, "success", fmt.Sprintf("Queued asset regeneration for %d videos", queuedCount))
	}
}
