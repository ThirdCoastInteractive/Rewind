package video_api

import (
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleGenerationRetry queues guided context generation or an audio range repair.
func HandleGenerationRetry(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := common.RequireSessionUser(c, sm); err != nil {
			return err
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		video, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), id, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}
		var in struct {
			Mode         string `json:"retryMode"`
			Instructions string `json:"retryInstructions"`
			Start        string `json:"repairStart"`
			End          string `json:"repairEnd"`
		}
		notice := func(message string) error {
			return datastar.NewSSE(c.Response(), c.Request()).PatchElementTempl(templates.GenerationRetryNotice(message))
		}
		if err := datastar.ReadSignals(c.Request(), &in); err != nil {
			return notice("Unable to read retry options.")
		}
		if len(in.Instructions) > 4000 {
			return notice("Please keep guidance under 4000 bytes.")
		}
		if in.Mode != "context" && in.Mode != "transcript" {
			return notice("Choose context or transcript repair.")
		}
		ctx := c.Request().Context()
		if in.Mode == "transcript" {
			start, end, msg := redoRangePlan(in.Start, in.End, in.Instructions, video)
			if msg != "" {
				return notice(msg)
			}
			r := transcription.RepairRange{Start: start, End: end, Instructions: in.Instructions}
			plan, err := r.Prepare(ctx, dbc.Queries(ctx), id)
			if err != nil {
				return notice(rangeRepairError(err))
			}
			if _, err := transcription.QueueRangeRepair(ctx, dbc, plan); err != nil {
				return notice(rangeRepairError(err))
			}
			return notice("Audio repair queued. Rewind saves the current transcript before replacement.")
		}
		q, tx, err := dbc.NewWithTX(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		if _, err = q.LockVideoForContext(ctx, id); err != nil {
			return err
		}
		busy, err := q.HasActiveContextJob(ctx, id)
		if err != nil {
			return err
		}
		if busy {
			return notice("Context generation is already queued or running. Check Processing status before retrying.")
		}
		if _, err = contextwindow.EnqueueRetry(ctx, q, id, in.Instructions); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		return notice("Fresh context generation queued with your guidance. Previous results remain available until it succeeds.")
	}
}
