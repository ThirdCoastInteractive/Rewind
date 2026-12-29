package admin

import (
	"fmt"
	"log/slog"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
)

// HandleTranscriptionBackfillPage renders the administrator word-timing queue.
func HandleTranscriptionBackfillPage(sm *auth.SessionManager) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(403, "Administrator required")
		}
		_, username, err := sm.GetSession(c.Request())
		if err != nil {
			return c.Redirect(302, "/login")
		}
		return templates.AdminTranscriptionBackfill(username).Render(c.Request().Context(), c.Response())
	}
}

// HandleTranscriptionBackfill reports spoken cues that need word times.
// It does not queue alignment or Whisper. Align missing is the repair path.
func HandleTranscriptionBackfill(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
			return c.String(403, "Administrator required")
		}
		var signals struct {
			VideoID string `json:"video_id"`
			All     bool   `json:"all_missing"`
		}
		if err := datastar.ReadSignals(c.Request(), &signals); err != nil {
			return c.String(400, "Invalid request")
		}
		target, err := transcription.ParseBackfillTarget(signals.VideoID, signals.All)
		if err != nil {
			return c.String(400, err.Error())
		}
		result, err := transcription.PreviewWordTimingBackfill(c.Request().Context(), dbc, target)
		if err != nil {
			slog.Error("preview word timings", "error", err)
			return c.String(500, "Could not check word timings.")
		}
		rows := result.Videos
		message := fmt.Sprintf("Videos checked %d · Missing word timings %d", result.Checked, countBackfillStatus(rows, "needs_word_timings"))
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		if err := sse.PatchElementTempl(templates.AdminWordTimingBackfillResult(message, rows), datastar.WithSelectorID("word-backfill-results")); err != nil {
			return err
		}
		return nil
	}
}

func countBackfillStatus(rows []templates.BackfillVideoRow, status string) int {
	n := 0
	for _, row := range rows {
		if row.Status == status {
			n++
		}
	}
	return n
}
