package video_api

import (
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type deadzoneSignals struct {
	DeadzoneStart string `json:"deadzoneStart"`
	DeadzoneEnd   string `json:"deadzoneEnd"`
}

// HandleVideoDeadzone saves a skip range, trims saved results inside it, or removes the range.
func HandleVideoDeadzone(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return echo.NewHTTPError(401)
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		video, err := common.RequireVideo(c, dbc.Queries(ctx), videoID, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}
		action := strings.TrimSpace(c.QueryParam("action"))
		notice, trimmed, err := applyVideoDeadzone(c, dbc, video, action)
		if c.QueryParam("render") != "1" {
			if err != nil {
				return echo.NewHTTPError(400, notice)
			}
			return c.JSON(200, map[string]string{"message": notice})
		}
		sse := datastar.NewSSE(c.Response(), c.Request())
		if patchErr := sse.PatchElementTempl(templates.VideoProcessingNotice(notice)); patchErr != nil {
			return patchErr
		}
		if trimmed {
			if patchErr := patchSpeakerIdentitySurfaces(c, dbc, sse, ""); patchErr != nil {
				return patchErr
			}
		}
		return HandleJobs(sm, dbc)(c)
	}
}

func applyVideoDeadzone(c echo.Context, dbc *db.DatabaseConnection, video *db.Video, action string) (string, bool, error) {
	ctx := c.Request().Context()
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return "Could not update the skip range.", false, err
	}
	defer tx.Rollback(ctx)
	duration := 0.0
	if video.DurationSeconds != nil && *video.DurationSeconds > 0 {
		duration = float64(*video.DurationSeconds)
	}
	switch action {
	case "save", "trim":
		var signals deadzoneSignals
		if err = datastar.ReadSignals(c.Request(), &signals); err != nil {
			return "Enter a start and end time.", false, err
		}
		start, err := deadzone.ParseClock(signals.DeadzoneStart)
		if err != nil {
			return err.Error(), false, err
		}
		end, err := deadzone.ParseClock(signals.DeadzoneEnd)
		if err != nil {
			return err.Error(), false, err
		}
		if action == "save" {
			saved, err := deadzone.Save(ctx, q, video.ID, start, end, duration)
			if err != nil {
				return err.Error(), false, err
			}
			if err = tx.Commit(ctx); err != nil {
				return "Could not save the skip range.", false, err
			}
			return "Transcription, chapters, speakers, sound events, visual search, and faces will skip " + deadzone.Clock(saved.StartSeconds) + "–" + deadzone.Clock(saved.EndSeconds) + ".", false, nil
		}
		result, err := deadzone.Trim(ctx, q, video.ID, start, end, duration)
		if err != nil {
			return err.Error(), false, err
		}
		if err = tx.Commit(ctx); err != nil {
			return "Could not trim that section.", false, err
		}
		return result.Notice(), true, nil
	case "remove":
		var zoneID pgtype.UUID
		if err = zoneID.Scan(strings.TrimSpace(c.QueryParam("zone"))); err != nil || !zoneID.Valid {
			return "That skip could not be found.", false, echo.NewHTTPError(400, "missing zone")
		}
		span, err := deadzone.Remove(ctx, q, video.ID, zoneID, duration)
		if err != nil {
			return err.Error(), false, err
		}
		if err = tx.Commit(ctx); err != nil {
			return "Could not remove the skip range.", false, err
		}
		return "Removed the skip from " + deadzone.Clock(span.Start) + " to " + deadzone.Clock(span.End) + ". Saved captions, speakers, and face samples stay.", false, nil
	default:
		return "Unknown skip action.", false, echo.NewHTTPError(400, "unknown action")
	}
}
