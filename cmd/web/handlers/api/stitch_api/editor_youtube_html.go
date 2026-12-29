package stitch_api

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func registerEditorYouTubeHTML(e *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	e.POST("/stitch/projects/:id/youtube/html", editorYouTubeHTML(sm, dbc))
}

func editorYouTubeHTML(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		owner, _, err := editorUser(c, sm, dbc)
		if err != nil {
			return err
		}
		project, err := editorID(c)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid project")
		}
		if editorReadOnly(c, sm, dbc, owner, project) {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("project is read only"))
		}
		c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, 64<<10)
		if err := c.Request().ParseForm(); err != nil {
			return editorUIError(c, sm, dbc, owner, project, fmt.Errorf("invalid YouTube metadata form"))
		}
		tags := splitLines(c.FormValue("tags"))
		chapters, err := parseYouTubeChapterLines(c.FormValue("chapters"))
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		snapshot, err := stitch.NewStore(dbc).SetYouTubePackaging(c.Request().Context(), owner, project, c.FormValue("description"), tags, chapters, c.FormValue("playlist"))
		if err != nil {
			return editorUIError(c, sm, dbc, owner, project, err)
		}
		return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
			templates.StitchYouTubeMetadata(project.String(), snapshot, false),
			datastar.WithSelectorID("stitch-youtube-metadata"),
		)
	}
}

func splitLines(value string) []string {
	var lines []string
	for _, line := range strings.Split(value, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func parseYouTubeChapterLines(value string) ([]stitch.YouTubeChapter, error) {
	var chapters []stitch.YouTubeChapter
	for lineNumber, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("chapter line %d must be MM:SS title", lineNumber+1)
		}
		seconds, err := parseChapterTime(parts[0])
		if err != nil {
			return nil, fmt.Errorf("chapter line %d: %w", lineNumber+1, err)
		}
		chapters = append(chapters, stitch.YouTubeChapter{Title: strings.TrimSpace(parts[1]), StartSeconds: seconds})
	}
	return chapters, nil
}

func parseChapterTime(value string) (float64, error) {
	parts := strings.Split(value, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("time must be MM:SS or HH:MM:SS")
	}
	last, err := strconv.ParseFloat(parts[len(parts)-1], 64)
	if err != nil || last < 0 || last >= 60 || math.IsNaN(last) || math.IsInf(last, 0) {
		return 0, fmt.Errorf("seconds must be from 0 up to 60")
	}
	minuteIndex := len(parts) - 2
	minute, err := strconv.ParseUint(parts[minuteIndex], 10, 32)
	if err != nil || minute >= 60 && len(parts) == 3 {
		return 0, fmt.Errorf("minutes must be valid")
	}
	seconds := float64(minute)*60 + last
	if len(parts) == 3 {
		hour, parseErr := strconv.ParseUint(parts[0], 10, 32)
		if parseErr != nil {
			return 0, fmt.Errorf("hours must be valid")
		}
		seconds += float64(hour) * 3600
	}
	return seconds, nil
}
