package video_api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func parseMLReleaseKind(r *http.Request, datastarSignals bool) (string, error) {
	var input struct {
		MLKind string `json:"mlKind"`
		Kind   string `json:"kind"`
	}
	var err error
	if datastarSignals {
		err = datastar.ReadSignals(r, &input)
	} else {
		err = json.NewDecoder(r.Body).Decode(&input)
	}
	if err != nil {
		return "", err
	}
	kind := strings.TrimSpace(input.Kind)
	if kind == "" {
		kind = strings.TrimSpace(input.MLKind)
	}
	if kind == "" {
		return "", fmt.Errorf("missing kind")
	}
	if kind == "all" {
		return "", nil
	}
	for _, r := range kind {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return "", fmt.Errorf("unknown kind")
		}
	}
	return kind, nil
}

// HandleReleaseParkedMLJobs moves claimable sweep rows for one kind into the
// active band. It does not cancel work and does not turn archive catchup on.
func HandleReleaseParkedMLJobs(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		kind, err := parseMLReleaseKind(c.Request(), datastarRender(c))
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "choose a kind")
		}
		ctx := c.Request().Context()
		n, err := dbc.Queries(ctx).ReleaseParkedMLJobs(ctx, &db.ReleaseParkedMLJobsParams{
			Priority: plugin.PriorityReleased,
			Kind:     kind,
		})
		if err != nil {
			return err
		}
		notice := fmt.Sprintf("Released %d parked jobs into the active queue. Archive catchup stays off.", n)
		events.Default.Notify("jobs_ui")
		if !datastarRender(c) {
			return c.JSON(http.StatusOK, map[string]any{"released": n, "notice": notice})
		}
		jobs, err := dbc.Queries(ctx).ListMLJobsForPage(ctx)
		if err != nil {
			return err
		}
		health, err := dbc.Queries(ctx).ListMLRuntimeHealth(ctx)
		if err != nil {
			return err
		}
		counts, err := dbc.Queries(ctx).CountMLJobs(ctx)
		if err != nil {
			return err
		}
		return patchMLJobs(c, dbc, jobs, health, counts, notice)
	}
}
