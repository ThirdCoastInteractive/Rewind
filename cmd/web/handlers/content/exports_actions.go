package content

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/transcription"
)

// RegisterExportActions mounts the held-export word-time align post.
// pages uses an empty prefix, same as RegisterExportCensorRoutes.
func RegisterExportActions(pages *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	if pages == nil {
		return
	}
	pages.POST("/exports/align", postExportAlignWords(sm, dbc))
}

func postExportAlignWords(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := exportsSession(c, sm); err != nil {
			return err
		}
		exportID := strings.TrimSpace(c.FormValue("export_id"))
		if exportID == "" {
			var signals struct {
				ExportID string `json:"export_id"`
			}
			_ = datastar.ReadSignals(c.Request(), &signals)
			exportID = strings.TrimSpace(signals.ExportID)
		}
		var id pgtype.UUID
		if err := id.Scan(exportID); err != nil || !id.Valid {
			return echo.NewHTTPError(http.StatusBadRequest, "export id required")
		}
		message := alignHeldExportWords(c, dbc, id)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.PatchElementTempl(templates.ExportAlignNotice(exportID, message), datastar.WithSelectorID("job-"+exportID+"-align"))
	}
}

func alignHeldExportWords(c echo.Context, dbc *db.DatabaseConnection, id pgtype.UUID) string {
	if dbc == nil {
		return "Word-time alignment needs the database."
	}
	ctx := c.Request().Context()
	row, err := dbc.Queries(ctx).StitchExportHoldInput(ctx, id)
	if err != nil || row == nil {
		return "That export could not be read."
	}
	if strings.TrimSpace(row.HoldReason) == "" {
		return "This export is not held for word times."
	}
	var snap stitch.RenderSnapshot
	if err := json.Unmarshal(row.DocumentSnapshot, &snap); err != nil {
		return "The export snapshot could not be read."
	}
	seen := map[string]bool{}
	var notes []string
	for _, cut := range stitch.ExportSourceCuts(snap.Document, snap.Options) {
		videoID := strings.TrimSpace(cut.VideoID)
		if videoID == "" || seen[videoID] {
			continue
		}
		seen[videoID] = true
		parsed := pgtype.UUID{}
		if err := parsed.Scan(videoID); err != nil || !parsed.Valid {
			notes = append(notes, "skipped "+videoID)
			continue
		}
		result, err := transcription.QueueWordTimingBackfill(ctx, dbc, transcription.BackfillTarget{VideoID: parsed})
		if err != nil {
			slog.Error("check held export word timings", "video_id", videoID, "error", err)
			notes = append(notes, videoID+": could not check word timings")
			continue
		}
		notes = append(notes, videoAlignCount(videoID, result))
	}
	if len(notes) == 0 {
		return "This hold has no source video to align."
	}
	return "Align word times. Saved cue text stays. " + strings.Join(notes, " ")
}

func videoAlignCount(videoID string, result transcription.BackfillResult) string {
	queued := 0
	for _, item := range result.Videos {
		if item.Status == "queued" || item.JobID != "" {
			queued++
		}
	}
	if queued == 0 {
		return videoID + " already has word times or could not be queued"
	}
	return fmt.Sprintf("%s queued %d", videoID, queued)
}
