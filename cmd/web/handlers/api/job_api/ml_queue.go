package job_api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// mlQueueStore is the query surface for the Jobs video-processing controls.
// RetryMLJob, SetMLJobPriority, and ReleaseParkedMLJobs are the same functions
// the JSON handlers and release_parked_ml_jobs call.
type mlQueueStore interface {
	RetryMLJob(ctx context.Context, id pgtype.UUID) (int64, error)
	SetMLJobPriority(ctx context.Context, arg *db.SetMLJobPriorityParams) (int64, error)
	ReleaseParkedMLJobs(ctx context.Context, arg *db.ReleaseParkedMLJobsParams) (int64, error)
	GetMLJobCard(ctx context.Context, id pgtype.UUID) (*db.GetMLJobCardRow, error)
}

var _ mlQueueStore = (*db.Queries)(nil)

var notifyJobsUI = func() { events.Default.Notify("jobs_ui") }

// RegisterMLQueueActions mounts hypermedia retry, priority, and release parked.
// The existing JSON routes are left in place.
func RegisterMLQueueActions(apiGroup *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	store := func(ctx context.Context) mlQueueStore {
		if dbc == nil {
			return nil
		}
		return dbc.Queries(ctx)
	}
	apiGroup.POST("/jobs/ml/release-parked", handleReleaseParkedMLJobs(sm, store))
	apiGroup.POST("/jobs/ml/:id/retry", handleMLJobRetryCard(sm, store))
	apiGroup.POST("/jobs/ml/:id/priority", handleMLJobPriorityCard(sm, store))
}

func handleMLJobRetryCard(sm *auth.SessionManager, store func(context.Context) mlQueueStore) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		q, err := mlQueueDB(c, store)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		n, err := q.RetryMLJob(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return echo.NewHTTPError(http.StatusConflict, "job is not retryable")
		}
		notifyJobsUI()
		row, err := loadMLJobCard(ctx, q, id)
		if err != nil {
			return err
		}
		return patchMLJobCard(c, row)
	}
}

func handleMLJobPriorityCard(sm *auth.SessionManager, store func(context.Context) mlQueueStore) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		priority, err := readMLPriority(c.Request())
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "priority must be between 1 and 1000")
		}
		q, err := mlQueueDB(c, store)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		n, err := q.SetMLJobPriority(ctx, &db.SetMLJobPriorityParams{ID: id, Priority: priority})
		if err != nil {
			return err
		}
		if n == 0 {
			return echo.NewHTTPError(http.StatusConflict, "job is not reorderable")
		}
		notifyJobsUI()
		row, err := loadMLJobCard(ctx, q, id)
		if err != nil {
			return err
		}
		return patchMLJobCard(c, row)
	}
}

func handleReleaseParkedMLJobs(sm *auth.SessionManager, store func(context.Context) mlQueueStore) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		q, err := mlQueueDB(c, store)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		n, err := q.ReleaseParkedMLJobs(ctx, &db.ReleaseParkedMLJobsParams{
			Priority: plugin.PriorityReleased,
			Kind:     "",
		})
		if err != nil {
			return err
		}
		if n > 0 {
			notifyJobsUI()
		}
		notice := fmt.Sprintf("Released %d parked jobs into the active queue. Archive catchup stays off.", n)
		body, err := json.Marshal(map[string]any{"jobsNotice": notice, "jobsBusy": false})
		if err != nil {
			return err
		}
		return datastar.NewSSE(c.Response(), c.Request()).PatchSignals(body)
	}
}

func mlQueueDB(c echo.Context, store func(context.Context) mlQueueStore) (mlQueueStore, error) {
	if store == nil {
		return nil, echo.NewHTTPError(http.StatusInternalServerError, "database unavailable")
	}
	q := store(c.Request().Context())
	if q == nil {
		return nil, echo.NewHTTPError(http.StatusInternalServerError, "database unavailable")
	}
	return q, nil
}

func loadMLJobCard(ctx context.Context, q mlQueueStore, id pgtype.UUID) (*db.ListRecentMLJobsRow, error) {
	job, err := q.GetMLJobCard(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && job == nil) {
		return nil, echo.NewHTTPError(http.StatusNotFound, "job not found")
	}
	if err != nil {
		return nil, err
	}
	return (*db.ListRecentMLJobsRow)(job), nil
}

func patchMLJobCard(c echo.Context, row *db.ListRecentMLJobsRow) error {
	if row == nil || !row.ID.Valid {
		return echo.NewHTTPError(http.StatusNotFound, "job not found")
	}
	sse := datastar.NewSSE(c.Response(), c.Request())
	return sse.PatchElementTempl(templates.MLJobPageCard(row), datastar.WithSelectorID("ml-job-"+row.ID.String()))
}

func readMLPriority(r *http.Request) (int32, error) {
	var signals map[string]json.RawMessage
	if err := datastar.ReadSignals(r, &signals); err != nil {
		return 0, err
	}
	raw, ok := signals["priority"]
	if !ok {
		return 0, fmt.Errorf("missing priority")
	}
	n, err := parseMLPriority(raw)
	if err != nil || n < 1 || n > 1000 {
		return 0, fmt.Errorf("priority must be between 1 and 1000")
	}
	return n, nil
}

func parseMLPriority(raw json.RawMessage) (int32, error) {
	var n int32
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, nil
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f == math.Trunc(f) {
		if f < math.MinInt32 || f > math.MaxInt32 {
			return 0, fmt.Errorf("overflow")
		}
		return int32(f), nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		parsed, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
		if err == nil {
			return int32(parsed), nil
		}
	}
	return 0, fmt.Errorf("priority")
}
