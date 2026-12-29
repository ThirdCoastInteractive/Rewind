package content

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

func stitchLibraryIncludeArchived(c echo.Context) bool {
	return strings.TrimSpace(c.QueryParam("archived")) == "1"
}

func stitchLibraryPageQuery(c echo.Context, includeArchived bool) string {
	params := url.Values{}
	for _, key := range []string{"user", "folder", "q"} {
		if value := strings.TrimSpace(c.QueryParam(key)); value != "" {
			params.Set(key, value)
		}
	}
	if includeArchived {
		params.Set("archived", "1")
	}
	return params.Encode()
}

func stitchLibraryListParams(view *templates.StitchLibraryView, page int) *db.ListStitchProjectsParams {
	if page < 1 {
		page = 1
	}
	args := &db.ListStitchProjectsParams{
		UserID:          view.FilterUser,
		FolderMode:      view.FolderMode,
		PageLimit:       stitchLibraryPageSize + 1,
		PageOffset:      int32((page - 1) * stitchLibraryPageSize),
		IncludeArchived: view.IncludeArchived,
	}
	if view.Folder != nil {
		args.FolderID = view.Folder.ID
	}
	if view.Query != "" {
		args.Query = &view.Query
		args.FolderMode = "all"
		view.FolderMode = "all"
	}
	return args
}

func stitchProjectIDs(projects []*db.ListStitchProjectsRow) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(projects))
	for _, p := range projects {
		if p != nil && p.ID.Valid {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

// HandleArchiveStitchProject archives a project owned by the signed-in user.
func HandleArchiveStitchProject(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return handleStitchProjectArchive(sm, dbc, true)
}

// HandleUnarchiveStitchProject returns an owned project to the default library list.
func HandleUnarchiveStitchProject(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return handleStitchProjectArchive(sm, dbc, false)
}

func handleStitchProjectArchive(sm *auth.SessionManager, dbc *db.DatabaseConnection, archive bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		userUUID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return c.Redirect(http.StatusFound, "/login")
		}
		id, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		q := dbc.Queries(ctx)
		project, err := q.GetStitchProject(ctx, id)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return c.String(http.StatusNotFound, "project not found")
			}
			return c.String(http.StatusInternalServerError, "could not update project")
		}
		if project == nil || project.CreatedBy != userUUID {
			return c.String(http.StatusNotFound, "project not found")
		}
		if archive {
			err = q.ArchiveStitchProject(ctx, &db.ArchiveStitchProjectParams{ID: id, CreatedBy: userUUID})
		} else {
			err = q.UnarchiveStitchProject(ctx, &db.UnarchiveStitchProjectParams{ID: id, CreatedBy: userUUID})
		}
		if err != nil {
			return c.String(http.StatusInternalServerError, "could not update project")
		}
		return stitchLibraryArchiveRefresh(c)
	}
}

func stitchLibraryReturnURL(c echo.Context) string {
	next := strings.TrimSpace(c.FormValue("next"))
	u, err := url.Parse(next)
	if err != nil || u.Host != "" || u.Path != "/stitch" || u.Opaque != "" || strings.HasPrefix(next, "//") {
		return "/stitch"
	}
	if u.RawQuery == "" {
		return "/stitch"
	}
	return "/stitch?" + u.RawQuery
}

func stitchLibraryArchiveRefresh(c echo.Context) error {
	destination := stitchLibraryReturnURL(c)
	if c.Request().Header.Get("X-Rewind-Stitch-Library") == "true" {
		href, _ := json.Marshal(destination)
		return datastar.NewSSE(c.Response().Writer, c.Request()).ExecuteScript("window.RewindStitchLibrary?.load(" + string(href) + ", 'replace')")
	}
	return c.Redirect(http.StatusFound, destination)
}
