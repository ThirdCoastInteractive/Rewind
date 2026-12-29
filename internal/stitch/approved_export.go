package stitch

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// ApprovedCaptionMode keeps a portrait project's saved caption mode.
// A landscape or square project exports with captions off.
func ApprovedCaptionMode(width, height int, projectMode string) string {
	if width > 0 && height > width {
		if mode := strings.TrimSpace(projectMode); mode != "" {
			return mode
		}
		return "burn"
	}
	return "none"
}

// EnsureApprovedExport queues one export for an approved cut at its current revision.
// The operation key replays an export that was already queued for that revision.
// A cover change does not call this.
func EnsureApprovedExport(ctx context.Context, dbc *db.DatabaseConnection, actor, project pgtype.UUID) error {
	if dbc == nil || dbc.Pool == nil || !project.Valid {
		return nil
	}
	var revision int64
	var status string
	var ready *int64
	var raw []byte
	var owner pgtype.UUID
	// sqlc-ok: one project's approval stamp and document for the export key
	err := dbc.QueryRow(ctx, `
		SELECT revision, review_status, upload_ready_revision, COALESCE(document, '{}'::jsonb), created_by
		FROM stitch_projects WHERE id = $1`, project).Scan(&revision, &status, &ready, &raw, &owner)
	if err != nil {
		return err
	}
	if status != ReviewUpload || ready == nil || *ready != revision {
		return nil
	}
	var document Document
	if err = json.Unmarshal(raw, &document); err != nil {
		return err
	}
	who := actor
	if !who.Valid {
		who = owner
	}
	_, err = NewStore(dbc).QueueExport(ctx, who, project, revision, fmt.Sprintf("approved-revision-%d", revision), RenderOptions{
		Format:      "mp4",
		Quality:     "high",
		Scope:       "all",
		CaptionMode: ApprovedCaptionMode(document.Width, document.Height, document.Settings.CaptionMode),
	})
	return err
}
