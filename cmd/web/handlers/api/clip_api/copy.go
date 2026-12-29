package clip_api

import (
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

// HandleCopy creates viewer-owned creative state pointing at the same source.
func HandleCopy(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		clip, err := q.GetClip(ctx, id)
		if err != nil {
			return echo.NewHTTPError(404, "clip not found")
		}
		if err := requireClipRead(c, sm, q, clip, user); err != nil {
			return err
		}
		copy, err := q.CopyClipForUser(ctx, &db.CopyClipForUserParams{ID: id, CreatedBy: user})
		if err != nil {
			return err
		}
		href := "/videos/" + copy.VideoID.String() + "/cut?clip=" + copy.ID.String()
		if c.Request().Header.Get("X-Rewind-Clip-Library") == "true" {
			return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.ClipLibraryNotice("Copied to Mine.", false, "", href))
		}
		return common.StudioActionRedirect(c, 303, href)
	}
}
