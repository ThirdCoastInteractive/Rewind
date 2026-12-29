package video_api

import (
	"fmt"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/download"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleFetchVideoComments queues only an explicit, authorized per-video request.
// The existing download workers perform bounded fetches, so this HTTP action stays quick.
func HandleFetchVideoComments(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		kind := strings.TrimSpace(c.QueryParam("kind"))
		if kind == "" {
			kind = download.ManualCommentsKind
		}
		if kind == "live_chat" {
			kind = download.ManualLiveChatKind
		}
		if kind != download.ManualCommentsKind && kind != download.ManualLiveChatKind {
			return c.String(400, "Choose comments or live chat")
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		video, err := common.RequireVideo(c, q, videoID, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}
		if strings.TrimSpace(video.Src) == "" {
			return c.String(409, "This video has no source URL to fetch")
		}
		job, err := q.EnqueueManualCommentFetch(ctx, &db.EnqueueManualCommentFetchParams{VideoID: videoID, ArchivedBy: user, Kind: kind})
		if err != nil {
			return c.String(500, "Could not queue the manual fetch")
		}
		if c.Request().Header.Get("Datastar-Request") != "" {
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			return sse.PatchElements(fmt.Sprintf(`<p id="comment-fetch-status-%s" role="status" class="text-xs text-muted">Fetch queued. <a class="underline" href="/jobs/%s">View job status</a>. Refresh saved comments when it finishes.</p>`, videoID.String(), job.ID.String()))
		}
		return c.JSON(202, map[string]any{"job_id": job.ID.String(), "video_id": videoID.String(), "kind": kind, "status": job.Status})
	}
}
