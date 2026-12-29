package stitch_api

import (
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

// CanListExport uses the same source authorization as serving an export file.
// Listing metadata must not expose sources outside the viewer's workspace.
func CanListExport(c echo.Context, dbc *db.DatabaseConnection, id pgtype.UUID) bool {
	job, err := dbc.Queries(c.Request().Context()).GetStitchJob(c.Request().Context(), id)
	return err == nil && requireStitchRenderJobSources(c, dbc, job) == nil
}

// ReadProject checks both the trusted store workspace and the HTTP actor's
// active workspace/source guards before returning shared creative state.
func ReadProject(c echo.Context, dbc *db.DatabaseConnection, user, id pgtype.UUID) (stitch.Snapshot, error) {
	if actor := common.ActorFrom(c); actor != nil && actor.TenantID != "" {
		if err := stitch.ValidateViewerWorkspace(c.Request().Context(), user, db.ParseTenant(actor.TenantID)); err != nil {
			return stitch.Snapshot{}, err
		}
	}
	snap, err := stitch.NewStore(dbc).ReadShared(c.Request().Context(), user, id)
	if err != nil {
		return snap, err
	}
	err = requireStitchDocumentSources(c, dbc, snap.Document, map[string]bool{}, 0)
	return snap, err
}

// FilterLibraryProjects validates each project and reuses successful HTTP source checks for this response.
func FilterLibraryProjects(c echo.Context, dbc *db.DatabaseConnection, viewer pgtype.UUID, projects []*db.ListStitchProjectsRow) []*db.ListStitchProjectsRow {
	ctx := c.Request().Context()
	if actor := common.ActorFrom(c); actor != nil && actor.TenantID != "" {
		if err := stitch.ValidateViewerWorkspace(ctx, viewer, db.ParseTenant(actor.TenantID)); err != nil {
			return nil
		}
	}
	store := stitch.NewStore(dbc)
	seen := make(map[string]bool)
	visible := make([]*db.ListStitchProjectsRow, 0, len(projects))
	for _, project := range projects {
		if ctx.Err() != nil {
			break
		}
		snap, err := store.ReadShared(ctx, viewer, project.ID)
		if err == nil && requireStitchDocumentSources(c, dbc, snap.Document, seen, 0) == nil {
			visible = append(visible, project)
		}
	}
	return visible
}
