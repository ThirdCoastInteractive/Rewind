// package job_api provides download job API handlers.
package job_api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
)

// HandleArchiveBatch serves POST /jobs/archive, archiving multiple completed download jobs at once.
func HandleArchiveBatch(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}

		var req struct {
			JobIDs []string `json:"job_ids"`
		}
		if err := c.Bind(&req); err != nil {
			return c.String(400, "invalid json")
		}

		if len(req.JobIDs) == 0 {
			return c.String(400, "no job ids provided")
		}

		// Convert string UUIDs to pgtype.UUID array
		jobUUIDs := make([]pgtype.UUID, len(req.JobIDs))
		for i, idStr := range req.JobIDs {
			var uuid pgtype.UUID
			if err := uuid.Scan(idStr); err != nil {
				return c.String(400, fmt.Sprintf("invalid job id: %s", idStr))
			}

			jobRow, err := dbc.Queries(c.Request().Context()).GetDownloadJobByID(c.Request().Context(), uuid)
			if err != nil || jobRow == nil {
				return c.String(404, fmt.Sprintf("job not found: %s", idStr))
			}

			jobUUIDs[i] = uuid
		}

		if err := dbc.Queries(c.Request().Context()).ArchiveJobs(c.Request().Context(), jobUUIDs); err != nil {
			slog.Error("failed to archive jobs", "count", len(jobUUIDs), "error", err)
			return c.String(500, "failed to archive jobs")
		}

		return jobActionResponse(c, map[string]any{"archived": len(jobUUIDs)}, fmt.Sprintf("Archived %d jobs. Video files are kept.", len(jobUUIDs)))
	}
}

// HandleStream streams job status updates via SSE.
func HandleStream(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}

		w := c.Response().Writer
		flusher, ok := w.(http.Flusher)
		if !ok {
			return c.String(500, "streaming unsupported")
		}

		common.SetSSEHeaders(c)
		last := map[string]string{}

		send := func(jobID, status, jobsHTML, homeHTML string) error {
			payload := map[string]string{
				"job_id":         jobID,
				"status":         status,
				"jobs_card_html": jobsHTML,
				"home_card_html": homeHTML,
			}
			b, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(w, "event: download_job\n"); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return err
			}
			flusher.Flush()
			return nil
		}

		renderJobsCard := func(ctx context.Context, j *db.DownloadJob, duplicates int) (string, error) {
			var buf bytes.Buffer
			if err := templates.DownloadJobCard(j, duplicates).Render(ctx, &buf); err != nil {
				return "", err
			}
			return buf.String(), nil
		}

		renderHomeCard := func(ctx context.Context, j *db.DownloadJob) (string, error) {
			job := templates.Job{
				ID:        j.ID.String(),
				URL:       j.URL,
				Status:    string(j.Status),
				Refresh:   j.Refresh,
				CreatedAt: j.CreatedAt.Time.Format("Jan 2, 2006 15:04"),
			}
			var buf bytes.Buffer
			if err := templates.JobCard(job).Render(ctx, &buf); err != nil {
				return "", err
			}
			return buf.String(), nil
		}

		// Subscribe before the first read so a commit during that read is not lost.
		// download_jobs notifies inserts. jobs_ui notifies row changes, including status.
		wake, unsubscribe := events.Default.Subscribe("download_jobs", "jobs_ui")
		defer unsubscribe()

		// Initial comment so proxies start streaming.
		_, _ = fmt.Fprintf(w, ": connected\n\n")
		flusher.Flush()

		read := func() error {
			if c.Request().Context().Err() != nil {
				return nil
			}
			ctx, cancel := context.WithTimeout(c.Request().Context(), 3*time.Second)
			dbJobs, err := dbc.Queries(ctx).ListRecentDownloadJobs(ctx)
			cancel()
			if err != nil {
				return nil
			}
			for _, j := range dbJobs {
				id := j.ID.String()
				lastError := ""
				if j.LastError != nil {
					lastError = *j.LastError
				}
				fingerprint := fmt.Sprintf("%s|%d|%v|%v|%s|%t|%s|%d",
					j.Status,
					j.Attempts,
					db.NilTimePtr(j.StartedAt),
					db.NilTimePtr(j.FinishedAt),
					lastError,
					j.Refresh,
					j.UpdatedAt.Time.UTC().Format(time.RFC3339Nano),
					j.DuplicateCount,
				)
				if last[id] == fingerprint {
					continue
				}
				last[id] = fingerprint

				duplicates := 1
				if j.DuplicateCount > 1 {
					duplicates = int(j.DuplicateCount)
				}
				jobsHTML, err := renderJobsCard(c.Request().Context(), templates.DownloadJobFromListRow(j), duplicates)
				if err != nil {
					continue
				}
				homeHTML, err := renderHomeCard(c.Request().Context(), templates.DownloadJobFromListRow(j))
				if err != nil {
					continue
				}
				if err := send(id, string(j.Status), jobsHTML, homeHTML); err != nil {
					return errJobStreamClosed
				}
			}
			return nil
		}
		heartbeat := time.NewTicker(jobStreamHeartbeat)
		defer heartbeat.Stop()
		return streamOnNotify(c.Request().Context(), wake, heartbeat.C, 0, read, func() error {
			if c.Request().Context().Err() != nil {
				return nil
			}
			if _, err := fmt.Fprintf(w, ": keepalive\n\n"); err != nil {
				return errJobStreamClosed
			}
			flusher.Flush()
			return nil
		})
	}
}
