package stitch

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/webhooks"
)

// NoteProjectChange records stitch.project_created or stitch.project_updated
// after a saved title, document, or metadata change. It does not fire for a
// YouTube id, a span snapshot, an unchanged cover, or a rolled-back duplicate.
// A failure here does not undo the project write.
func NoteProjectChange(ctx context.Context, dbc *db.DatabaseConnection, project pgtype.UUID, created bool) {
	if dbc == nil || !project.Valid {
		return
	}
	noteProjectChange(ctx, dbc.Queries(ctx), project, created)
}

func noteProjectChange(ctx context.Context, q *db.Queries, project pgtype.UUID, created bool) {
	row, err := q.GetStitchProjectEvent(ctx, project)
	if err != nil || row == nil {
		slog.Warn("stitch project event", "project_id", project.String(), "error", err)
		return
	}
	data := map[string]any{
		"project_id": row.ID.String(),
		"title":      row.Title,
	}
	if row.FolderID.Valid {
		data["folder_id"] = row.FolderID.String()
	}
	kind := webhooks.EventStitchUpdated
	if created {
		kind = webhooks.EventStitchCreated
	}
	if err = webhooks.Publish(ctx, q, kind, pgtype.UUID{}, data); err != nil {
		slog.Warn("stitch project event", "project_id", project.String(), "error", err)
	}
}
