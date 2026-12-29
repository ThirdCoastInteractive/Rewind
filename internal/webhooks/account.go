package webhooks

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// eventAccounts returns the accounts that may receive this event.
// A webhook fires only when its owner is in this set: the project owner,
// a project editor, the export's account, or the account that archived the video.
func eventAccounts(ctx context.Context, q *db.Queries, ev *db.DomainEvent, data map[string]any) ([]pgtype.UUID, error) {
	if ev == nil {
		return nil, nil
	}
	found := map[string]pgtype.UUID{}
	projectID, hasProject := dataUUID(data, "project_id")
	exportID, hasExport := dataUUID(data, "export_id")
	videoID, hasVideo := dataUUID(data, "video_id")
	if !hasVideo && ev.VideoID.Valid {
		videoID = ev.VideoID
		hasVideo = true
	}
	if !hasProject && !hasExport && !hasVideo {
		return nil, nil
	}
	if q == nil {
		return nil, fmt.Errorf("database is required")
	}
	if hasProject {
		if err := addProjectAccounts(ctx, q, projectID, found); err != nil {
			return nil, err
		}
	}
	if hasExport {
		if err := addExportAccounts(ctx, q, exportID, found); err != nil {
			return nil, err
		}
	}
	if hasVideo {
		owner, err := q.VideoOwner(ctx, videoID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		addAccount(found, owner)
	}
	out := make([]pgtype.UUID, 0, len(found))
	for _, id := range found {
		out = append(out, id)
	}
	return out, nil
}

func addProjectAccounts(ctx context.Context, q *db.Queries, projectID pgtype.UUID, found map[string]pgtype.UUID) error {
	owner, err := q.StitchProjectOwner(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	addAccount(found, owner)
	editors, err := q.ListWebhookProjectEditors(ctx, projectID)
	if err != nil {
		return err
	}
	for _, editor := range editors {
		addAccount(found, editor)
	}
	return nil
}

func addExportAccounts(ctx context.Context, q *db.Queries, exportID pgtype.UUID, found map[string]pgtype.UUID) error {
	row, err := q.StitchExportOwner(ctx, exportID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && row != nil {
		addAccount(found, row.CreatedBy)
		if row.ProjectID.Valid {
			return addProjectAccounts(ctx, q, row.ProjectID, found)
		}
		return nil
	}
	owner, err := q.ClipExportOwner(ctx, exportID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	addAccount(found, owner)
	return nil
}

func addAccount(found map[string]pgtype.UUID, id pgtype.UUID) {
	if found == nil || !id.Valid {
		return
	}
	found[uuidText(id)] = id
}

func dataUUID(data map[string]any, key string) (pgtype.UUID, bool) {
	if data == nil {
		return pgtype.UUID{}, false
	}
	text, ok := data[key].(string)
	if !ok {
		return pgtype.UUID{}, false
	}
	parsed, err := uuid.Parse(strings.TrimSpace(text))
	if err != nil {
		return pgtype.UUID{}, false
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, true
}

func sameAccount(rowUser, actor pgtype.UUID) bool {
	return rowUser.Valid && actor.Valid && rowUser.Bytes == actor.Bytes
}

func accountAllowed(user pgtype.UUID, allowed []pgtype.UUID) bool {
	if !user.Valid {
		return false
	}
	for _, id := range allowed {
		if sameAccount(user, id) {
			return true
		}
	}
	return false
}
