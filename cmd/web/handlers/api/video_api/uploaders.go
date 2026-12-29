package video_api

import (
	"fmt"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

type uploaderOption struct {
	Name       string `json:"name"`
	VideoCount int64  `json:"videoCount"`
}

// HandleUploaderOptions lazily supplies the native uploader combobox. Keeping
// this out of the page render makes the library shell independent of catalog size.
func HandleUploaderOptions(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := sm.GetSession(c.Request()); err != nil {
			return c.JSON(401, map[string]string{"error": "unauthorized"})
		}
		rows, err := dbc.Queries(c.Request().Context()).SearchUploaders(c.Request().Context(), strings.TrimSpace(c.QueryParam("q")))
		if err != nil {
			return err
		}
		options := make([]uploaderOption, 0, len(rows))
		choices := make([]templates.UploaderChoice, 0, len(rows))
		for _, row := range rows {
			options = append(options, uploaderOption{Name: row.Uploader, VideoCount: row.VideoCount})
			label := fmt.Sprintf("%d videos", row.VideoCount)
			if row.VideoCount == 1 {
				label = "1 video"
			}
			choices = append(choices, templates.UploaderChoice{Name: row.Uploader, Label: label})
		}
		if c.QueryParam("render") == "1" {
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			return sse.PatchElementTempl(templates.UploaderOptions(choices), datastar.WithSelectorID("uploader-options"))
		}
		return c.JSON(200, options)
	}
}
