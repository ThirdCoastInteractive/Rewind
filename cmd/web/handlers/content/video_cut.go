package content

import (
	"log/slog"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/cmd/web/templates/components"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/discard"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleVideoCutPage serves GET /videos/:id/cut, rendering the clip editor for a video.
func HandleVideoCutPage(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userUUID, username, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(302, "/login")
		}

		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}

		videoRow, err := common.RequireVideo(c, dbc.Queries(c.Request().Context()), videoUUID, plugin.ActionVideoRead)
		if err != nil || videoRow == nil {
			return c.String(404, "video not found")
		}

		videoData, err := dbc.Queries(c.Request().Context()).GetVideoWithDownloadJob(c.Request().Context(), videoUUID)
		if err != nil {
			slog.Error("failed to fetch video", "error", err)
			return c.String(404, "video not found")
		}

		video := templates.VideoDetail{
			ID:        videoData.VideoID.String(),
			Src:       videoData.Src,
			Title:     videoData.Title,
			Info:      videoData.Info,
			SpoolDir:  "",
			VideoPath: common.DerefString(videoRow.VideoPath),
			CreatedAt: videoData.VideoCreatedAt.Time.Format("January 2, 2006 at 3:04 PM"),
		}

		if videoData.SpoolDir != nil {
			video.SpoolDir = *videoData.SpoolDir
		}

		clips, err := dbc.Queries(c.Request().Context()).ListClipsByVideo(c.Request().Context(), videoUUID)
		if err != nil {
			slog.Warn("failed to fetch clips for cut page", "error", err, "video_id", videoUUID)
			clips = []*db.Clip{}
		}

		keybindings := map[string]string{}
		if rows, err := dbc.Queries(c.Request().Context()).GetUserKeybindings(c.Request().Context(), userUUID); err == nil {
			keybindings = common.KeybindingsRowsToMap(rows)
		}

		discardRecords, err := discard.New(dbc.Pool).List(c.Request().Context(), userUUID.String(), uuid.UUID(videoUUID.Bytes))
		if err != nil {
			slog.Warn("failed to fetch video discards", "error", err, "video_id", videoUUID)
		}
		ctx := components.WithClipViewer(c.Request().Context(), userUUID, sm.GetAccessLevel(c.Request()) == auth.AccessAdmin || common.LiveWorkspaceWrite())
		ctx = components.WithClipDiscards(ctx, discardRecords)
		return templates.VideoCutPage(video, clips, username, keybindings).Render(ctx, c.Response())
	}
}
