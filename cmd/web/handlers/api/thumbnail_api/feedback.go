package thumbnail_api

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/feedback"
	"thirdcoast.systems/rewind/internal/thumbs"
)

// RegisterFeedback installs the shared retry-request endpoint. It is mounted
// outside /stitch because overlays and thumbnails share this workflow.
func RegisterFeedback(e *echo.Echo, sm *auth.SessionManager, dbc *db.DatabaseConnection, runtime thumbs.Runtime, exportsDir string) {
	h := &handler{sm: sm, db: dbc, svc: runtime.Service, runtime: runtime, exportsDir: exportsDir}
	e.POST("/feedback/retry", h.retryFeedback)
}

func (h *handler) retryFeedback(c echo.Context) error {
	a, err := h.authenticate(c, true)
	if err != nil {
		return err
	}
	kind := c.QueryParam("kind")
	if kind == "" {
		kind = "thumbnail"
	}
	target, err := common.ParseUUID(c.QueryParam("target_id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid retry target")
	}
	var signals struct {
		Note string `json:"thumbRetryNote"`
	}
	if err = datastar.ReadSignals(c.Request(), &signals); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid retry request")
	}
	project, err := common.ParseUUID(c.QueryParam("project_id"))
	if err != nil && kind == "thumbnail" {
		thumbnail, getErr := h.svc.Get(c.Request().Context(), a.actor, target)
		if getErr != nil {
			return mapError(getErr)
		}
		project = thumbnail.ProjectID
	} else if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid feedback project")
	}
	actor := feedback.Actor{UserID: a.actor.UserID, ActorID: a.actor.ActorID, Kind: a.actor.Kind, Name: a.actor.Name}
	if _, err = feedback.NewService(h.db).RequestRetry(c.Request().Context(), actor, kind, target, project, signals.Note); err != nil {
		return mapFeedbackError(err)
	}
	if kind != "thumbnail" {
		return c.NoContent(http.StatusAccepted)
	}
	thumbnail, err := h.svc.Get(c.Request().Context(), a.actor, target)
	if err != nil {
		return mapError(err)
	}
	data, err := h.buildEditor(c, a.actor, thumbnail.ProjectID, &thumbnail)
	if err != nil {
		return mapError(err)
	}
	data.RetryStatus = "Retry requested"
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(templates.ThumbnailEditor(data), datastar.WithSelectorID("thumb-editor"))
}

func mapFeedbackError(err error) error {
	if err == feedback.ErrNotFound {
		return echo.NewHTTPError(http.StatusNotFound, "feedback target not found")
	}
	return echo.NewHTTPError(http.StatusUnprocessableEntity, err.Error())
}
