package video_api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type speakerUnlinkInput struct {
	SpeakerLabel string `json:"speaker_label"`
	Speaker      string `json:"speaker"`
}

// HandleSpeakerIdentityUnlink removes one video's speaker → person tag.
func HandleSpeakerIdentityUnlink(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		q := dbc.Queries(c.Request().Context())
		if _, err = common.RequireVideo(c, q, videoID, plugin.ActionVideoWrite); err != nil {
			return err
		}
		var in speakerUnlinkInput
		render := strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") || c.QueryParam("render") == "1"
		if strings.EqualFold(strings.TrimSpace(c.Request().Header.Get("Datastar-Request")), "true") {
			if err = datastar.ReadSignals(c.Request(), &in); err != nil {
				return speakerIdentityRespond(c, true, http.StatusBadRequest, "Invalid unlink request.")
			}
		} else if err = c.Bind(&in); err != nil {
			return speakerIdentityRespond(c, render, http.StatusBadRequest, "Invalid unlink request.")
		}
		label := strings.TrimSpace(in.SpeakerLabel)
		if label == "" {
			label = strings.TrimSpace(in.Speaker)
		}
		if _, err = speakeridentity.Unlink(c.Request().Context(), dbc, speakeridentity.UnlinkInput{
			VideoID: videoID, Speaker: label, ActorID: userID,
		}); err != nil {
			return speakerUnlinkError(c, render, err)
		}
		if render {
			sse := datastar.NewSSE(c.Response().Writer, c.Request())
			return patchSpeakerIdentitySurfaces(c, dbc, sse, label)
		}
		return c.NoContent(http.StatusNoContent)
	}
}

func speakerUnlinkError(c echo.Context, render bool, err error) error {
	switch {
	case errors.Is(err, speakeridentity.ErrInvalidInput):
		return speakerIdentityRespond(c, render, http.StatusBadRequest, "Choose a speaker label on this video.")
	case errors.Is(err, speakeridentity.ErrInvalidSpeaker):
		return speakerIdentityRespond(c, render, http.StatusConflict, "That speaker label is not on this video.")
	case errors.Is(err, speakeridentity.ErrNoTurns):
		return speakerIdentityRespond(c, render, http.StatusConflict, "No speaker turns are saved for this video.")
	default:
		return speakerIdentityRespond(c, render, http.StatusInternalServerError, "Could not unlink this speaker.")
	}
}
