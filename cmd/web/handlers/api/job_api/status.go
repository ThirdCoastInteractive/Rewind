package job_api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

// HandleStatus serves GET /jobs/:id/status, streaming real-time job progress updates via SSE.
func HandleStatus(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		jobUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}

		// Set up SSE
		common.SetSSEHeaders(c)

		sse := datastar.NewSSE(c.Response().Writer, c.Request())

		ctx := c.Request().Context()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		keepalive := time.NewTicker(15 * time.Second)
		defer keepalive.Stop()
		timeout := time.NewTimer(2 * time.Hour)
		defer timeout.Stop()

		var lastKey string

		for {
			select {
			case <-ctx.Done():
				slog.Info("SSE connection closed by client", "job_id", jobUUID)
				return nil
			case <-timeout.C:
				slog.Warn("SSE connection timeout", "job_id", jobUUID)
				return nil
			case <-keepalive.C:
				if err := common.WriteSSEKeepalive(c); err != nil {
					return nil
				}
			case <-ticker.C:
				job, stages, videoAvailable, err := dbc.Queries(ctx).GetDownloadJobDetail(ctx, jobUUID)
				if err != nil {
					slog.Error("failed to fetch job for SSE", "error", err, "job_id", jobUUID)
					return err
				}

				stageKey, _ := json.Marshal(stages)
				key := fmt.Sprintf("%s:%t:%t:%s", job.Status, job.FinishPartial, videoAvailable, stageKey)
				if key != lastKey {
					lastKey = key
					if err := sse.PatchElementTempl(templates.JobDetailCard(job, stages, videoAvailable)); err != nil {
						slog.Error("failed to send SSE patch", "error", err, "job_id", jobUUID)
						return nil
					}
				}
				if downloadDetailFinished(job, stages) {
					return nil
				}
			}
		}
	}
}

func downloadDetailFinished(job *db.DownloadJob, stages []*db.ListDownloadJobStagesRow) bool {
	switch job.Status {
	case db.JobStatusSucceeded, db.JobStatusFailed, db.JobStatusCancelled:
	default:
		return false
	}
	for _, stage := range stages {
		switch stage.Status {
		case db.JobStatusQueued, db.JobStatusProcessing:
			return false
		}
	}
	return true
}
