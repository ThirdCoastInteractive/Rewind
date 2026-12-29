package content

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/creators"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleSetVideoProtected serves POST /videos/:id/protected.
// The same people who can delete the video can mark it protected.
// Block deletion skips the video when a filter selects it. Delete video on the page still asks for confirmation.
func HandleSetVideoProtected(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := sm.GetSession(c.Request())
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		videoUUID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		videoRow, err := common.RequireVideo(c, dbc.Queries(ctx), videoUUID, plugin.ActionVideoWrite)
		if err != nil {
			return err
		}
		admin := sm.GetAccessLevel(c.Request()) == auth.AccessAdmin
		if !admin && userID != videoRow.ArchivedBy.String() && !common.LiveWorkspaceWrite() {
			return c.String(http.StatusForbidden, "forbidden")
		}
		if err := dbc.Queries(ctx).SetVideoProtected(ctx, &db.SetVideoProtectedParams{
			ID:        videoUUID,
			Protected: checkedForm(c.FormValue("protected")),
		}); err != nil {
			slog.Error("set video protected", "error", err, "video_id", videoUUID)
			return c.String(http.StatusInternalServerError, "failed to update protection")
		}
		return c.Redirect(http.StatusSeeOther, "/videos/"+videoUUID.String())
	}
}

// HandleSetChannelProtected serves POST /channels/view/protected.
// Any signed-in user can mark a channel. Legacy uploader posts resolve only
// when exactly one channel identity matches; UUID posts are canonical.
func HandleSetChannelProtected(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		if _, _, err := sm.GetSession(c.Request()); err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		if rawID := strings.TrimSpace(c.FormValue("channel_id")); rawID != "" {
			var id pgtype.UUID
			if err := id.Scan(rawID); err != nil || !id.Valid {
				return c.String(http.StatusBadRequest, "invalid channel_id")
			}
			n, err := dbc.Queries(c.Request().Context()).SetChannelProtectedByID(c.Request().Context(), &db.SetChannelProtectedByIDParams{ChannelRowID: id, Protected: checkedForm(c.FormValue("protected"))})
			if err != nil {
				slog.Error("set channel protection by id", "error", err, "channel_id", id)
				return c.String(http.StatusInternalServerError, "failed to update protection")
			}
			if n == 0 {
				return c.String(http.StatusNotFound, "channel not found")
			}
			return c.Redirect(http.StatusSeeOther, "/creators/channels/"+id.String())
		}
		name := strings.TrimSpace(c.FormValue("uploader"))
		if name == "" {
			return c.String(http.StatusBadRequest, "missing uploader")
		}
		ctx := c.Request().Context()
		matches, err := creators.New(dbc).LookupChannelsByUploader(ctx, name)
		if err != nil || len(matches) != 1 {
			return c.Redirect(http.StatusSeeOther, "/creators?q="+url.QueryEscape(name))
		}
		var id pgtype.UUID
		if err := id.Scan(matches[0].ID); err != nil || !id.Valid {
			return c.Redirect(http.StatusSeeOther, "/creators?q="+url.QueryEscape(name))
		}
		n, err := dbc.Queries(ctx).SetChannelProtectedByID(ctx, &db.SetChannelProtectedByIDParams{
			ChannelRowID: id,
			Protected:    checkedForm(c.FormValue("protected")),
		})
		if err != nil {
			slog.Error("set channel protected", "error", err, "uploader", name)
			return c.String(http.StatusInternalServerError, "failed to update protection")
		}
		if n == 0 {
			return c.String(http.StatusNotFound, "channel not found")
		}
		return c.Redirect(http.StatusSeeOther, "/creators/channels/"+id.String())
	}
}

func checkedForm(v string) bool {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
