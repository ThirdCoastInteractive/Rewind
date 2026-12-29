// package job_api provides download job API handlers.
package job_api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// downloadJobRetrier is the store HandleRetry uses. *db.Queries implements it.
// A succeeded job is conflict unless force is set, including when an MCP
// retry_job call reaches this handler.
type downloadJobRetrier interface {
	GetDownloadJobByID(ctx context.Context, id pgtype.UUID) (*db.DownloadJob, error)
	RetryDownloadJobIfStatus(ctx context.Context, params *db.RetryDownloadJobIfStatusParams) (int64, error)
}

// HandleRetry serves POST /jobs/:id/retry, re-enqueuing a failed download job.
// Retrying a succeeded job without force=true returns 409.
func HandleRetry(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return handleRetry(sm, dbc, func(ctx context.Context) downloadJobRetrier {
		if dbc == nil {
			return nil
		}
		return dbc.Queries(ctx)
	})
}

func handleRetry(sm *auth.SessionManager, dbc *db.DatabaseConnection, store func(context.Context) downloadJobRetrier) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}

		jobUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}

		q := store(c.Request().Context())
		if q == nil {
			return c.String(http.StatusInternalServerError, "failed to retry job")
		}
		jobRow, err := q.GetDownloadJobByID(c.Request().Context(), jobUUID)
		if err != nil || jobRow == nil {
			return c.String(http.StatusNotFound, "job not found")
		}
		if jobRow.Kind == "assets" || db.IsAssetJobParent(jobRow) {
			return echo.NewHTTPError(http.StatusConflict, "This is an asset generation job. Retry assets from the video's Processing tab.")
		}

		if err := requireDiscussionRetryActor(jobRow, userID); err != nil {
			return err
		}
		if manualDiscussionJob(jobRow) {
			if dbc == nil {
				return c.String(http.StatusForbidden, "Only the requesting user can retry this comment/chat fetch")
			}
			if _, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), jobRow.VideoID, plugin.ActionVideoWrite); err != nil {
				return err
			}
		}

		switch jobRow.Status {
		case db.JobStatusFailed:
		case db.JobStatusSucceeded:
			if !retryForced(c) {
				return echo.NewHTTPError(http.StatusConflict, "succeeded jobs need force=true to re-run")
			}
		default:
			return echo.NewHTTPError(http.StatusConflict, "only failed or completed downloads can be retried")
		}

		// Match the status we authorized. A worker or another retry may have
		// changed it since GetDownloadJobByID.
		rows, err := q.RetryDownloadJobIfStatus(c.Request().Context(), &db.RetryDownloadJobIfStatusParams{
			ID: jobUUID, Status: jobRow.Status,
		})
		if err != nil {
			slog.Error("failed to retry job", "job_id", jobUUID, "error", err)
			return c.String(http.StatusInternalServerError, "failed to retry job")
		}

		if rows != 1 {
			return echo.NewHTTPError(http.StatusConflict, "download changed before retry, check its current status")
		}
		return jobActionResponse(c, map[string]any{"status": "queued"}, "Download queued for retry.")
	}
}

func retryForced(c echo.Context) bool {
	if retryTruthy(c.QueryParam("force")) {
		return true
	}
	ct := strings.ToLower(c.Request().Header.Get(echo.HeaderContentType))
	if strings.Contains(ct, "json") && c.Request().Body != nil {
		var body struct {
			Force any `json:"force"`
		}
		if err := json.NewDecoder(c.Request().Body).Decode(&body); err == nil {
			switch v := body.Force.(type) {
			case bool:
				return v
			case string:
				return retryTruthy(v)
			case float64:
				return v != 0
			}
		}
		return false
	}
	return retryTruthy(c.FormValue("force"))
}

func retryTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// HandleCancel cancels a running download job.

func manualDiscussionJob(job *db.DownloadJob) bool {
	return job != nil && (job.Kind == "comments" || job.Kind == "live-chat")
}

// Cookie-backed manual requests remain owned by the user who requested them.
func requireDiscussionRetryActor(job *db.DownloadJob, userID pgtype.UUID) error {
	if manualDiscussionJob(job) && (!userID.Valid || !job.ArchivedBy.Valid || userID != job.ArchivedBy) {
		return echo.NewHTTPError(http.StatusForbidden, "Only the requesting user can retry this comment/chat fetch")
	}
	return nil
}
