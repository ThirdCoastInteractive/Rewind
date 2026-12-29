// package video_api provides video-related API handlers.
package video_api

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/download"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/internal/videoid"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleRedownload requests a full media download for an existing video.
func HandleRedownload(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userUUID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}

		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}

		videoRow, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoUUID, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}

		recoverKick := c.QueryParam("kick_vod") == "true"
		src, ok := redownloadSource(videoRow.Src, videoRow.Info.RawJSON(), recoverKick)
		if !ok {
			return c.String(409, "Can't identify the original Kick recording. Use the VOD link for this broadcast.")
		}

		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		if recoverKick {
			if videoRow.IngestOpen {
				return c.String(409, "This recording is still being captured.")
			}
			local, err := queueRetainedKick(ctx, q, videoRow, ingest.CanRecoverKickSpool)
			if err != nil {
				slog.Error("queue retained Kick recording", "video_id", videoUUID, "error", err)
				return c.String(500, "Could not check the saved recording. No new download was started.")
			}
			if local != nil {
				return redownloadResponse(c, local.DownloadJobID, local.Status, local.ID)
			}
		}
		job, err := enqueueRedownload(ctx, q, src, userUUID)
		if err != nil {
			slog.Error("failed to create redownload job", "error", err)
			return c.String(500, "failed to create download job")
		}
		slog.Info("requested redownload job", "job_id", job.ID, "video_id", videoUUID)
		return redownloadResponse(c, job.ID, job.Status, pgtype.UUID{})
	}
}

func redownloadResponse(c echo.Context, id pgtype.UUID, status db.JobStatus, ingestID pgtype.UUID) error {
	if strings.TrimSpace(c.Request().Header.Get("Sec-Fetch-Site")) != "" {
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.ExecuteScript(fmt.Sprintf("window.RewindNavigation.navigate('/jobs/%s')", id.String()))
	}
	response := map[string]any{"job_id": id.String(), "status": status}
	if ingestID.Valid {
		response["ingest_job_id"] = ingestID.String()
	}
	return c.JSON(200, response)
}

// Only the latest linked media capture is eligible. A matching URL alone
// may refer to a different broadcast or a metadata-only job.
func queueRetainedKick(ctx context.Context, q db.Querier, video *db.Video, available func(*db.DownloadJob, *db.Video) bool) (*db.EnqueueIngestJobRow, error) {
	jobs, err := q.ListDownloadJobsByVideoID(ctx, &db.ListDownloadJobsByVideoIDParams{VideoID: video.ID, VideoSrc: video.Src})
	if err != nil {
		return nil, err
	}
	for _, job := range jobs {
		if job == nil || job.Kind != "video" || job.Refresh {
			continue
		}
		if job.Status == db.JobStatusQueued || job.Status == db.JobStatusProcessing {
			return nil, nil
		}
		if job.VideoID != video.ID || job.Status != db.JobStatusSucceeded {
			continue
		}
		if !available(job, video) {
			return nil, nil
		}
		return q.EnqueueIngestJob(ctx, job.ID)
	}
	return nil, nil
}

// Always resolve from the authorized video, never the asset job URL or a
// client-supplied URL. A live channel may now be showing a different broadcast.
func redownloadSource(src string, info []byte, requireKickVOD bool) (string, bool) {
	if vod, ok := download.KickRecoveryURL(src, info); ok {
		return vod, true
	}
	normalized, host, _ := videoid.NormalizeSourceURL(src)
	if requireKickVOD || (host == "kick.com" && (videoid.IsLiveChannelURL(normalized) ||
		download.IsKickVODURL(normalized) || strings.Contains(normalized, "/livestreams/"))) {
		return "", false
	}
	return src, true
}

// Coalesce clicks for the same immutable recording. Neither an old completed
// download nor a metadata refresh satisfies a media recovery request.
func enqueueRedownload(ctx context.Context, q db.Querier, src string, user pgtype.UUID) (*db.DownloadJob, error) {
	if download.IsKickVODURL(src) {
		enqueued, err := q.EnqueueDownloadJobOnce(ctx, &db.EnqueueDownloadJobOnceParams{
			URL: src, ArchivedBy: user, ExtraArgs: []string{}, ActiveOnly: true, Refresh: false,
		})
		if err != nil {
			return nil, err
		}
		return q.GetDownloadJobByID(ctx, enqueued.ID)
	}
	return q.EnqueueDownloadJob(ctx, &db.EnqueueDownloadJobParams{
		URL: src, ArchivedBy: user, ExtraArgs: []string{}, Refresh: false,
	})
}
