package video_api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Register mounts POST /videos/:id/automation-hold on the /api group.
func Register(api *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	if api == nil {
		return
	}
	api.POST("/videos/:id/automation-hold", HandleSetAutomationHold(sm, dbc))
}

// HandleSetAutomationHold serves POST /api/videos/:id/automation-hold.
// Form and JSON bodies both accept kinds and clear. clear removes the listed
// kinds, or every kind when kinds is empty or contains all.
func HandleSetAutomationHold(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userUUID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if dbc == nil || dbc.Pool == nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "database unavailable")
		}
		ctx := c.Request().Context()
		videoRow, err := common.RequireVideo(c, dbc.Queries(ctx), videoUUID, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}
		admin := sm.GetAccessLevel(c.Request()) == auth.AccessAdmin
		respond := func(status int, message string, hold []byte) error {
			if c.QueryParam("render") == "1" {
				return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.VideoAutomationHoldStatus(hold, message))
			}
			return echo.NewHTTPError(status, message)
		}
		if !admin && userUUID != videoRow.ArchivedBy && !common.LiveWorkspaceWrite() {
			return respond(http.StatusForbidden, "You do not have permission to change this video's automation.", videoRow.AutomationHold)
		}
		kinds, reason, clear, err := parseAutomationHoldRequest(c)
		if err != nil {
			return respond(http.StatusBadRequest, "Invalid automation hold.", videoRow.AutomationHold)
		}
		var prev []byte
		err = func() error {
			v, err := sqlcQueries(dbc).AutomationHoldHandleSetAutomationHoldArgs(ctx, videoUUID)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&prev, v); err != nil {
				return err
			}
			return nil
		}()
		if err != nil {
			if err == pgx.ErrNoRows {
				return echo.NewHTTPError(http.StatusNotFound, "video not found")
			}
			slog.Error("load automation hold", "error", err, "video_id", videoUUID.String())
			return echo.NewHTTPError(http.StatusInternalServerError, "failed to update automation hold")
		}
		next, err := ingest.BuildHold(prev, kinds, reason, "user:"+userUUID.String(), clear)
		if err != nil {
			return respond(http.StatusBadRequest, err.Error(), prev)
		}
		tag, err := dbc.Exec(ctx, `UPDATE videos SET automation_hold = $2::jsonb, updated_at = NOW() WHERE id = $1`, videoUUID, string(next))
		if err != nil {
			slog.Error("save automation hold", "error", err, "video_id", videoUUID.String())
			return respond(http.StatusInternalServerError, "Could not save automation settings.", prev)
		}
		if tag.RowsAffected() == 0 {
			return echo.NewHTTPError(http.StatusNotFound, "video not found")
		}
		if c.QueryParam("render") == "1" {
			return respond(http.StatusOK, "Automation settings saved.", next)
		}
		if automationHoldWantsJSON(c.Request()) {
			var doc any
			if err := json.Unmarshal(next, &doc); err != nil {
				doc = map[string]any{}
			}
			return c.JSON(http.StatusOK, map[string]any{
				"video_id":        videoUUID.String(),
				"clear":           clear,
				"automation_hold": doc,
			})
		}
		return c.Redirect(http.StatusSeeOther, "/videos/"+videoUUID.String())
	}
}

func parseAutomationHoldRequest(c echo.Context) (kinds []string, reason string, clear bool, err error) {
	r := c.Request()
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		var body struct {
			Kinds  []string `json:"kinds"`
			Reason string   `json:"reason"`
			Clear  bool     `json:"clear"`
		}
		if err = json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, "", false, err
		}
		return splitHoldKinds(body.Kinds), strings.TrimSpace(body.Reason), body.Clear, nil
	}
	if err = r.ParseForm(); err != nil {
		return nil, "", false, err
	}
	return splitHoldKinds(r.Form["kinds"]), strings.TrimSpace(r.FormValue("reason")), isTruthyQueryParam(r.FormValue("clear")), nil
}

func splitHoldKinds(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

func automationHoldWantsJSON(r *http.Request) bool {
	if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return true
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "application/json") && !strings.Contains(accept, "text/html")
}
