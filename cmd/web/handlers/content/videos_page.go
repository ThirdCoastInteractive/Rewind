package content

import (
	"log/slog"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/search"
)

// HandleVideosPage serves GET /videos, rendering the video library grid.
func HandleVideosPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, username, err := sm.GetSession(c.Request())
		if err != nil {
			return c.Redirect(302, "/login")
		}

		// Render a fast shell; the videos grid is loaded asynchronously via Datastar SSE
		// from /api/videos/index (which also respects the current query string).
		creatorNames, listErr := dbc.Queries(c.Request().Context()).ListCreatorNameOptions(c.Request().Context())
		if listErr != nil {
			slog.Error("failed to list creators for video search", "error", listErr)
			creatorNames = nil
		}
		creators := make([]*db.ListCreatorsRow, 0, len(creatorNames))
		for _, creator := range creatorNames {
			creators = append(creators, &db.ListCreatorsRow{ID: creator.ID, Name: creator.Name})
		}
		filters := map[string]string{}
		for key, values := range c.QueryParams() {
			if len(values) > 0 {
				filters[key] = values[0]
			}
		}
		filters["search_in"] = search.NormalizeLibrarySearchIn(filters["search_in"])
		applyVideosPageScope(c, dbc, userID, filters)
		return templates.Videos(nil, creators, username, filters).Render(c.Request().Context(), c.Response())
	}
}
