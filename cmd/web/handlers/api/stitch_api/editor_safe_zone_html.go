package stitch_api

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

// RegisterEditorSafeZoneHTML registers the server-rendered safe-zone check used by the Stitch editor.
func RegisterEditorSafeZoneHTML(e *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	e.GET("/stitch/projects/:id/safe-zone/html", editorSafeZoneHTML(sm, dbc))
}

func editorSafeZoneHTML(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		uid, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		user, err := dbc.Queries(ctx).SelectUserByID(ctx, uid)
		if err != nil || user == nil || !user.Enabled {
			return echo.NewHTTPError(http.StatusUnauthorized, "account disabled")
		}
		projectID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		snap, err := ReadProject(c, dbc, uid, projectID)
		if err != nil {
			return err
		}
		report := stitch.CheckTeaserSafeZone(snap.Document, false, nil)
		report.Warnings = append(report.Warnings, "faces_unchecked")
		view := templates.StitchSafeZoneView{Checked: true, Report: report}
		return patchSafeZoneHTML(c, view)
	}
}

func patchSafeZoneHTML(c echo.Context, view templates.StitchSafeZoneView) error {
	sse := datastar.NewSSE(c.Response().Writer, c.Request())
	return sse.PatchElementTempl(templates.StitchSafeZoneReport(view), datastar.WithSelectorID("stitch-safe-zone-report"))
}
