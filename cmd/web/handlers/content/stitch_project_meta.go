package content

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

type stitchProjectMeta struct {
	ParentProjectID string `json:"parent_project_id"`
	ParentTitle     string `json:"parent_title"`
	YouTubeVideoID  string `json:"youtube_video_id"`
}

// RegisterStitchProjectMetaRoutes registers parent, YouTube id, safe-zone, and the read used to fill those controls.
func RegisterStitchProjectMetaRoutes(g *echo.Group, sm *auth.SessionManager, dbc *db.DatabaseConnection) {
	registerStitchProjectMetaHTML(g, sm, dbc)
	g.POST("/stitch/projects/:id/parent", handleStitchSetParent(sm, dbc))
	g.POST("/stitch/projects/:id/youtube-id", handleStitchSetYouTubeID(sm, dbc))
	g.GET("/stitch/projects/:id/safe-zone", handleStitchSafeZone(sm, dbc))
	g.GET("/stitch/projects/:id/meta", handleStitchProjectMeta(sm, dbc))
}

func handleStitchProjectMeta(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, projectID, _, err := stitchMetaProject(c, sm, dbc)
		if err != nil {
			return err
		}
		meta, err := loadStitchProjectMeta(c, dbc, user, projectID)
		if err != nil {
			return stitchMetaError(c, err)
		}
		return c.JSON(http.StatusOK, meta)
	}
}

func handleStitchSetParent(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, projectID, _, err := stitchMetaProject(c, sm, dbc)
		if err != nil {
			return err
		}
		if err = stitchMetaCanWrite(c, sm, dbc, user, projectID); err != nil {
			return err
		}
		raw, ok, err := readStitchMetaField(c, "parent_project_id")
		if err != nil {
			return err
		}
		if !ok {
			return echo.NewHTTPError(http.StatusBadRequest, "parent_project_id is required")
		}
		var parent *pgtype.UUID
		if raw != "" {
			parsed, parseErr := common.ParseUUID(raw)
			if parseErr != nil {
				return echo.NewHTTPError(http.StatusBadRequest, "invalid parent_project_id")
			}
			parent = &parsed
		}
		if err = stitch.NewStore(dbc).SetParent(c.Request().Context(), user, projectID, parent); err != nil {
			return stitchMetaError(c, err)
		}
		meta, err := loadStitchProjectMeta(c, dbc, user, projectID)
		if err != nil {
			return stitchMetaError(c, err)
		}
		return c.JSON(http.StatusOK, meta)
	}
}

func handleStitchSetYouTubeID(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		user, projectID, _, err := stitchMetaProject(c, sm, dbc)
		if err != nil {
			return err
		}
		if err = stitchMetaCanWrite(c, sm, dbc, user, projectID); err != nil {
			return err
		}
		raw, ok, err := readStitchMetaField(c, "youtube_video_id")
		if err != nil {
			return err
		}
		if !ok {
			return echo.NewHTTPError(http.StatusBadRequest, "youtube_video_id is required")
		}
		if len(raw) > 128 {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid youtube_video_id")
		}
		youtubeID := raw
		if err = stitch.NewStore(dbc).SetYouTubeID(c.Request().Context(), user, projectID, &youtubeID); err != nil {
			return stitchMetaError(c, err)
		}
		meta, err := loadStitchProjectMeta(c, dbc, user, projectID)
		if err != nil {
			return stitchMetaError(c, err)
		}
		return c.JSON(http.StatusOK, meta)
	}
}

func handleStitchSafeZone(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		_, _, snap, err := stitchMetaProject(c, sm, dbc)
		if err != nil {
			return err
		}
		// Faces are not queried. The checker leaves warnings empty, so add faces_unchecked here.
		report := stitch.CheckTeaserSafeZone(snap.Document, false, nil)
		return c.JSON(http.StatusOK, withFacesUnchecked(report))
	}
}

func stitchMetaProject(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection) (pgtype.UUID, pgtype.UUID, stitch.Snapshot, error) {
	user, err := stitchMetaUser(c, sm, dbc)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, stitch.Snapshot{}, err
	}
	projectID, err := common.RequireUUIDParam(c, "id")
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, stitch.Snapshot{}, err
	}
	snap, err := stitch_api.ReadProject(c, dbc, user, projectID)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, stitch.Snapshot{}, stitchMetaError(c, err)
	}
	return user, projectID, snap, nil
}

func stitchMetaUser(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection) (pgtype.UUID, error) {
	uid, _, err := common.RequireSessionUser(c, sm)
	if err != nil {
		return pgtype.UUID{}, err
	}
	user, err := dbc.Queries(c.Request().Context()).SelectUserByID(c.Request().Context(), uid)
	if err != nil || user == nil || !user.Enabled {
		return pgtype.UUID{}, echo.NewHTTPError(http.StatusUnauthorized, "account disabled")
	}
	return uid, nil
}

func stitchMetaCanWrite(c echo.Context, sm *auth.SessionManager, dbc *db.DatabaseConnection, user, projectID pgtype.UUID) error {
	ctx := c.Request().Context()
	project, err := dbc.Queries(ctx).GetStitchProject(ctx, projectID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return echo.NewHTTPError(http.StatusNotFound, "project not found")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "could not load project")
	}
	if project == nil {
		return echo.NewHTTPError(http.StatusNotFound, "project not found")
	}
	admin := sm.GetAccessLevel(c.Request()) == auth.AccessAdmin
	granted := false
	if project.CreatedBy != user && !admin {
		granted, err = dbc.Queries(ctx).HasStitchEditorGrant(ctx, &db.HasStitchEditorGrantParams{ProjectID: projectID, UserID: user})
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "could not check access")
		}
	}
	if stitch.EditorReadOnly(user, project.CreatedBy, granted, admin) {
		return echo.NewHTTPError(http.StatusForbidden, "view only")
	}
	return nil
}

func loadStitchProjectMeta(c echo.Context, dbc *db.DatabaseConnection, user, projectID pgtype.UUID) (stitchProjectMeta, error) {
	var parent pgtype.UUID
	var youtube pgtype.Text
	err := dbc.QueryRow(c.Request().Context(), `SELECT parent_project_id, youtube_video_id FROM stitch_projects WHERE id=$1`, projectID).Scan(&parent, &youtube)
	if errors.Is(err, pgx.ErrNoRows) {
		return stitchProjectMeta{}, stitch.ErrNotFound
	}
	if err != nil {
		return stitchProjectMeta{}, err
	}
	meta := stitchProjectMeta{ParentProjectID: uuidText(parent)}
	if youtube.Valid {
		meta.YouTubeVideoID = strings.TrimSpace(youtube.String)
	}
	if parent.Valid {
		meta.ParentTitle = stitchParentTitle(c, dbc, user, parent)
	}
	return meta, nil
}

func withFacesUnchecked(report stitch.SafeReport) stitch.SafeReport {
	for _, warning := range report.Warnings {
		if warning == "faces_unchecked" {
			return report
		}
	}
	report.Warnings = append(report.Warnings, "faces_unchecked")
	return report
}

func stitchParentTitle(c echo.Context, dbc *db.DatabaseConnection, user, parent pgtype.UUID) string {
	if !parent.Valid || dbc == nil {
		return ""
	}
	snap, err := stitch_api.ReadProject(c, dbc, user, parent)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(snap.Document.Title)
}

func readStitchMetaField(c echo.Context, key string) (string, bool, error) {
	media := c.Request().Header.Get(echo.HeaderContentType)
	if strings.Contains(media, "json") {
		c.Request().Body = http.MaxBytesReader(c.Response().Writer, c.Request().Body, 1<<20)
		dec := json.NewDecoder(c.Request().Body)
		var payload map[string]json.RawMessage
		if err := dec.Decode(&payload); err != nil {
			return "", false, echo.NewHTTPError(http.StatusBadRequest, "invalid request body")
		}
		var extra any
		if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
			return "", false, echo.NewHTTPError(http.StatusBadRequest, "request body must contain one JSON value")
		}
		raw, ok := payload[key]
		if !ok || string(raw) == "null" {
			return "", ok && string(raw) == "null", nil
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", false, echo.NewHTTPError(http.StatusBadRequest, "invalid "+key)
		}
		return strings.TrimSpace(value), true, nil
	}
	if err := c.Request().ParseForm(); err != nil {
		return "", false, echo.NewHTTPError(http.StatusBadRequest, "invalid request body")
	}
	if _, present := c.Request().Form[key]; !present {
		return "", false, nil
	}
	return strings.TrimSpace(c.Request().FormValue(key)), true, nil
}

func stitchMetaError(c echo.Context, err error) error {
	if err == nil {
		return nil
	}
	var httpErr *echo.HTTPError
	if errors.As(err, &httpErr) {
		return err
	}
	var conflict *stitch.ConflictError
	var databaseError *pgconn.PgError
	switch {
	case errors.As(err, &databaseError):
		c.Logger().Error(err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "The editor could not complete this request. Please retry."})
	case errors.As(err, &conflict):
		return c.JSON(http.StatusConflict, map[string]any{"error": "revision conflict", "current_revision": conflict.CurrentRevision})
	case errors.Is(err, stitch.ErrNotFound):
		return c.JSON(http.StatusNotFound, map[string]string{"error": "project not found"})
	case errors.Is(err, stitch.ErrParentNotFound):
		return c.JSON(http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, stitch.ErrDisabled):
		return c.JSON(http.StatusConflict, map[string]string{"error": "editor is disabled"})
	case errors.Is(err, stitch.ErrSelfParent):
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
}
