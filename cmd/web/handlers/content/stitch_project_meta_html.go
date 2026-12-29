package content

import (
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func registerStitchProjectMetaHTML(g *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	g.POST("/stitch/projects/:id/parent-html", handleStitchSetParentHTML(sm, dbc))
	g.POST("/stitch/projects/:id/youtube-id-html", handleStitchSetYouTubeIDHTML(sm, dbc))
	g.POST("/stitch/projects/:id/unlock", handleStitchUnlockHTML(sm, dbc))
}

func handleStitchSetParentHTML(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, projectID, snapshot, err := stitchMetaProject(c, sm, dbc)
		if err != nil {
			return err
		}
		if err = stitchMetaCanWrite(c, sm, dbc, user, projectID); err != nil {
			return err
		}
		if err = c.Request().ParseForm(); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid project link form")
		}
		var parent *pgtype.UUID
		if c.FormValue("clear") != "true" {
			if raw := strings.TrimSpace(c.FormValue("parent_project_id")); raw != "" {
				parsed, parseErr := common.ParseUUID(raw)
				if parseErr != nil {
					return echo.NewHTTPError(http.StatusBadRequest, "invalid parent project ID")
				}
				parent = &parsed
			}
		}
		if err = stitch.NewStore(dbc).SetParent(c.Request().Context(), user, projectID, parent); err != nil {
			return stitchMetaError(c, err)
		}
		return patchProjectLinks(c, dbc, user, projectID, snapshot, "")
	}
}

func handleStitchSetYouTubeIDHTML(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, projectID, snapshot, err := stitchMetaProject(c, sm, dbc)
		if err != nil {
			return err
		}
		if err = stitchMetaCanWrite(c, sm, dbc, user, projectID); err != nil {
			return err
		}
		if err = c.Request().ParseForm(); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid YouTube ID form")
		}
		youtubeID := strings.TrimSpace(c.FormValue("youtube_video_id"))
		if c.FormValue("clear") == "true" {
			youtubeID = ""
		}
		if len(youtubeID) > 128 {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid YouTube video ID")
		}
		if err = stitch.NewStore(dbc).SetYouTubeID(c.Request().Context(), user, projectID, &youtubeID); err != nil {
			return stitchMetaError(c, err)
		}
		return patchProjectLinks(c, dbc, user, projectID, snapshot, "")
	}
}

func handleStitchUnlockHTML(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, projectID, snapshot, err := stitchMetaProject(c, sm, dbc)
		if err != nil {
			return err
		}
		if err = stitchMetaCanWrite(c, sm, dbc, user, projectID); err != nil {
			return err
		}
		result, err := stitch.NewStore(dbc).UnlockUploaded(c.Request().Context(), user, projectID)
		if err != nil {
			if msg := stitch.ReviewUserMessage(err); msg != "" && msg != "Could not update the project." {
				return echo.NewHTTPError(stitchReviewHTTPStatus(err), msg)
			}
			return stitchMetaError(c, err)
		}
		notice := "Unlocked. Reload this page to edit."
		if !result.Changed {
			notice = "This project is already unlocked."
		}
		return patchProjectLinks(c, dbc, user, projectID, snapshot, notice)
	}
}

func patchProjectLinks(c echo.Context, dbc *db.DatabaseConnection, user, projectID pgtype.UUID, snapshot stitch.Snapshot, unlockNotice string) error {
	meta, err := loadStitchProjectMeta(c, dbc, user, projectID)
	if err != nil {
		return stitchMetaError(c, err)
	}
	rows, err := dbc.Queries(c.Request().Context()).ListYouTubeUploadsByProject(c.Request().Context(), projectID)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "could not load project YouTube uploads")
	}
	uploads := make([]templates.YouTubeUploadView, 0, len(rows))
	for _, row := range rows {
		uploads = append(uploads, templates.YouTubeUploadFromDB(row))
	}
	return datastar.NewSSE(c.Response().Writer, c.Request()).PatchElementTempl(
		templates.StitchProjectLinks(projectID.String(), snapshot, meta.ParentProjectID, meta.ParentTitle, meta.YouTubeVideoID, uploads, false, unlockNotice),
		datastar.WithSelectorID("stitch-project-links"),
	)
}
