package schedule

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

// EnsureApprovedExports queues an export for every current approval that still
// has a live source video and no existing export attempt for this revision.
// Cover approval gates publishing. The cut can render while a cover is pending.
// Approval age does not limit the sweep. The time argument is unused.
func EnsureApprovedExports(ctx context.Context, dbc *db.DatabaseConnection, _ time.Time) error {
	if dbc == nil || dbc.Pool == nil {
		return nil
	}
	// sqlc-ok: current approvals with a live source and no export at this revision
	rows, err := dbc.Query(ctx, `
		WITH approved AS MATERIALIZED (
		    SELECT stitch_projects.id
		    FROM stitch_projects
		    WHERE archived_at IS NULL
		      AND review_status = 'upload'
		      AND revision = upload_ready_revision
		      AND COALESCE(youtube_video_id, '') = ''
		      AND NOT EXISTS (
		          SELECT 1 FROM youtube_uploads yu
		          WHERE yu.project_id = stitch_projects.id AND yu.status = 'uploaded'
		      )
		      AND NOT EXISTS (
		          SELECT 1 FROM stitch_jobs j
		          WHERE j.project_id = stitch_projects.id
		            AND (j.render_kind = 'export' OR j.render_kind IS NULL)
		            AND j.superseded_at IS NULL
		            AND j.project_revision = stitch_projects.revision
		            AND (
		                (j.status = 'ready' AND j.file_deleted_at IS NULL AND j.file_path <> '')
		                OR j.status IN ('queued', 'processing', 'error', 'cancelled')
		            )
		      )
		)
		SELECT approved.id
		FROM approved
		JOIN stitch_primary_videos((SELECT COALESCE(array_agg(id), '{}'::uuid[]) FROM approved)) AS prim
		  ON prim.project_id = approved.id
		JOIN videos v ON v.id = prim.video_id AND v.deleted_at IS NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []pgtype.UUID
	for rows.Next() {
		var id pgtype.UUID
		if err = rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, id := range ids {
		if err = stitch.EnsureApprovedExport(ctx, dbc, pgtype.UUID{}, id); err != nil {
			slog.Error("approved export", "project_id", uuid.UUID(id.Bytes).String(), "error", err)
		}
	}
	return nil
}
