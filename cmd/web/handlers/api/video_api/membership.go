package video_api

import (
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleMembership changes only the caller's personal library, never content.
// Register POST and DELETE /api/videos/:id/save using save=true/false.
func HandleMembership(sm *auth.SessionManager, dbc *db.DatabaseConnection, save bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := sm.GetSession(c.Request())
		if err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized)
		}
		uid, vid := parseOptionalUUID(user), parseOptionalUUID(c.Param("id"))
		if !uid.Valid || !vid.Valid {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid identifier")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		if _, err := common.RequireVideo(c, q, vid, plugin.ActionVideoRead); err != nil {
			return err
		}
		if save {
			err = q.SaveUserVideo(ctx, &db.SaveUserVideoParams{UserID: uid, VideoID: vid})
		} else {
			err = q.RemoveUserVideo(ctx, &db.RemoveUserVideoParams{UserID: uid, VideoID: vid})
		}
		if err != nil {
			return err
		}
		if strings.TrimSpace(c.Request().Header.Get("Sec-Fetch-Site")) != "" {
			message := "Removed from Mine."
			if save {
				message = "Saved to Mine."
			}
			body := fmt.Sprintf(`<p id="personal-library-status" role="status" class="text-sm mb-3">%s</p>`, html.EscapeString(message))
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			return sse.PatchElements(body, datastar.WithSelectorID("personal-library-status"))
		}
		return c.JSON(http.StatusOK, map[string]bool{"saved": save})
	}
}
