package job_api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
)

// LogEntry represents a single log line from yt-dlp
type LogEntry struct {
	ID        int64     `json:"id"`
	Stream    string    `json:"stream"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"created_at"`
}

// LogsResponse is the response type for paginated job logs
type LogsResponse struct {
	Logs   []LogEntry `json:"logs"`
	Total  int64      `json:"total"`
	Limit  int        `json:"limit"`
	Offset int        `json:"offset"`
}

// The page uses a stable ID cursor while new lines arrive. Older clients
// can still page by offset. Reject negative and overflowing SQL offsets.
func logPage(r *http.Request) (limit, offset int, before int64) {
	params := r.URL.Query()
	n, err := strconv.ParseInt(params.Get("limit"), 10, 32)
	if err != nil || n < 1 {
		n = 50
	}
	limit = min(int(n), 1000)
	before = math.MaxInt64
	if id, err := strconv.ParseInt(params.Get("before"), 10, 64); err == nil && id > 0 {
		return limit, 0, id
	}
	if off, err := strconv.ParseInt(params.Get("offset"), 10, 32); err == nil && off > 0 {
		offset = int(off)
	}
	return
}

func logStreamCursor(r *http.Request) int64 {
	var cursor int64
	for _, value := range []string{r.URL.Query().Get("after"), r.Header.Get("Last-Event-ID")} {
		if id, err := strconv.ParseInt(value, 10, 64); err == nil && id > cursor {
			cursor = id
		}
	}
	return cursor
}

// HandleLogs returns paginated logs for a specific job (JSON)
func HandleLogs(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}

		jobUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}

		// Fetch the job
		_, err = dbc.Queries(c.Request().Context()).GetDownloadJobStatus(c.Request().Context(), jobUUID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return c.JSON(404, map[string]string{"error": "Job not found"})
			}
			slog.Error("failed to fetch job", "error", err)
			return c.JSON(500, map[string]string{"error": "Failed to fetch job"})
		}

		limit, offset, before := logPage(c.Request())
		// Fetch logs (DESC order, then reverse)
		logs, err := dbc.Queries(c.Request().Context()).GetYtdlpLogsForJobPaginated(c.Request().Context(), &db.GetYtdlpLogsForJobPaginatedParams{
			JobID:      jobUUID,
			BeforeID:   before,
			PageLimit:  int32(limit),
			PageOffset: int32(offset),
		})
		if err != nil {
			slog.Error("failed to fetch ytdlp logs", "error", err)
			return c.JSON(500, map[string]string{"error": "Failed to fetch logs"})
		}

		// Get total count
		totalCount, err := dbc.Queries(c.Request().Context()).CountYtdlpLogsForJob(c.Request().Context(), jobUUID)
		if err != nil {
			slog.Error("failed to count logs", "error", err)
			totalCount = 0
		}

		// Reverse to show oldest first
		result := make([]LogEntry, len(logs))
		for i, log := range logs {
			result[len(logs)-1-i] = LogEntry{
				ID:        log.ID,
				Stream:    string(log.Stream),
				Message:   log.Message,
				CreatedAt: log.CreatedAt.Time,
			}
		}

		return c.JSON(200, LogsResponse{
			Logs:   result,
			Total:  totalCount,
			Limit:  limit,
			Offset: offset,
		})
	}
}

// HandleLogsStream streams logs via SSE as they're written
func HandleLogsStream(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}

		jobUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}

		// Fetch the job
		_, err = dbc.Queries(c.Request().Context()).GetDownloadJobStatus(c.Request().Context(), jobUUID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return c.JSON(404, map[string]string{"error": "Job not found"})
			}
			slog.Error("failed to fetch job", "error", err)
			return c.JSON(500, map[string]string{"error": "Failed to fetch job"})
		}

		// Set SSE headers
		c.Response().Header().Set("Content-Type", "text/event-stream")
		c.Response().Header().Set("Cache-Control", "no-cache")
		c.Response().Header().Set("Connection", "keep-alive")
		c.Response().Header().Set("X-Accel-Buffering", "no") // Disable nginx buffering

		w := c.Response().Writer
		flusher, ok := w.(http.Flusher)
		if !ok {
			return c.JSON(500, map[string]string{"error": "Streaming not supported"})
		}

		afterID := logStreamCursor(c.Request())
		const batchSize = 256
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		keepalive := time.NewTicker(15 * time.Second)
		defer keepalive.Stop()
		timeout := time.NewTimer(2 * time.Hour)
		defer timeout.Stop()

		ctx := c.Request().Context()

		for {
			select {
			case <-ctx.Done():
				return nil
			case <-timeout.C:
				return nil
			case <-keepalive.C:
				if err := common.WriteSSEKeepalive(c); err != nil {
					return nil
				}
			case <-ticker.C:
				// Check terminal status first. A final line committed just before
				// completion must be included in the subsequent read.
				q := dbc.Queries(ctx)
				status, statusErr := q.GetDownloadJobStatus(ctx, jobUUID)
				if errors.Is(statusErr, pgx.ErrNoRows) {
					return nil
				}
				for {
					logs, err := q.GetYtdlpLogsForJobSince(ctx, &db.GetYtdlpLogsForJobSinceParams{
						JobID: jobUUID, AfterID: afterID, BatchSize: batchSize,
					})
					if err != nil {
						slog.Error("failed to fetch new ytdlp logs", "error", err)
						break
					}
					for _, log := range logs {
						data, err := json.Marshal(LogEntry{ID: log.ID, Stream: string(log.Stream), Message: log.Message, CreatedAt: log.CreatedAt.Time})
						if err != nil {
							return err
						}
						if _, err = fmt.Fprintf(c.Response(), "id: %d\nevent: log\ndata: %s\n\n", log.ID, data); err != nil {
							return nil
						}
						afterID = log.ID
					}
					if len(logs) > 0 {
						flusher.Flush()
					}
					if len(logs) == batchSize {
						continue
					}
					if statusErr == nil && (status == db.JobStatusSucceeded || status == db.JobStatusFailed || status == db.JobStatusCancelled) {
						_, _ = fmt.Fprintf(c.Response(), "event: complete\ndata: {\"status\": %q}\n\n", status)
						flusher.Flush()
						return nil
					}
					break
				}
			}
		}
	}
}
