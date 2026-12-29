package content

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/clipcoverage"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleVideoCoverage serves the same result as get_video_coverage. The player
// requests a fragment so loading transcript data never delays playback.
func HandleVideoCoverage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		viewer, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		if _, err := common.RequireVideoPreviewMetadata(c, q, id, plugin.ActionVideoRead); err != nil {
			return err
		}
		episodes, err := clipcoverage.Load(ctx, q, viewer, db.CoverageEpisodesParams{Episode: id, PageSize: 1}, false)
		if err != nil {
			return err
		}
		if len(episodes) == 0 {
			return echo.NewHTTPError(http.StatusNotFound)
		}
		c.Response().Header().Set("Cache-Control", "private, no-store")
		if c.QueryParam("timeline") == "1" {
			return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.EpisodeCoverage(episodes[0]))
		}
		return c.JSON(http.StatusOK, episodes[0])
	}
}
