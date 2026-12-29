package job_api

import (
	"log/slog"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
)

// HandleFinish serves POST /jobs/:id/finish. A running download stops and the
// media already on disk is archived. A failed download with no video yet can
// be archived the same way, without starting the capture over.
func HandleFinish(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		jobUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		job, err := q.GetDownloadJobByID(ctx, jobUUID)
		if err != nil || job == nil {
			return c.String(404, "job not found")
		}
		if job.Kind != "video" || job.Refresh {
			return c.String(409, "only a video download can be stopped and kept")
		}
		if job.FinishPartial && job.Status == db.JobStatusProcessing {
			return jobActionResponse(c, map[string]any{"status": "stopping"}, "Stopping. What has already downloaded will be archived.")
		}

		switch job.Status {
		case db.JobStatusProcessing:
			n, err := q.RequestDownloadFinish(ctx, jobUUID)
			if err != nil {
				slog.Error("request download finish", "job_id", jobUUID, "error", err)
				return c.String(500, "failed to stop download")
			}
			if n == 0 {
				return c.String(409, "download is no longer running")
			}
			return jobActionResponse(c, map[string]any{"status": "stopping"}, "Stopping. What has already downloaded will be archived.")
		case db.JobStatusFailed:
			if job.VideoID.Valid {
				return c.String(409, "this download already has a video")
			}
			n, err := q.ReopenFailedDownloadForFinish(ctx, jobUUID)
			if err != nil {
				slog.Error("reopen download for finish", "job_id", jobUUID, "error", err)
				return c.String(500, "failed to archive the download")
			}
			if n == 0 {
				return c.String(409, "nothing from this download can be archived")
			}
			return jobActionResponse(c, map[string]any{"status": "stopping"}, "Archiving the part that was already downloaded.")
		default:
			return c.String(409, "this download is not running")
		}
	}
}
