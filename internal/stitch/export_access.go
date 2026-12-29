package stitch

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

// ValidateExportSnapshotSources checks an immutable export document against the
// viewer's current workspace and source-video permissions.
func (s *Store) ValidateExportSnapshotSources(ctx context.Context, viewer pgtype.UUID, document Document) error {
	if s == nil || s.db == nil {
		return ErrNotFound
	}
	if s.db.Pool == nil {
		return ErrNotFound
	}
	tx, err := s.db.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := validateSources(ctx, tx, viewer, document); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ValidateExportJobAccess checks current project/workspace access and all
// sources referenced by the job's immutable snapshot (or legacy columns).
// Admins may cross project grants, but still pass workspace/source checks.
func (s *Store) ValidateExportJobAccess(ctx context.Context, viewer, jobID pgtype.UUID, admin bool) error {
	if s == nil || s.db == nil || s.db.Pool == nil || !viewer.Valid || !jobID.Valid {
		return ErrNotFound
	}
	var createdBy pgtype.UUID
	var projectID pgtype.UUID
	var snapshot, segments, filters []byte
	var title, format, quality string
	err := func() error {
		v, err := sqlcQueries(s.db.Pool).ExportAccessValidateExportJobAccessArgs(ctx, jobID)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&createdBy, v.CreatedBy); err != nil {
			return err
		}
		if err = sqlcAssign(&projectID, v.ProjectID); err != nil {
			return err
		}
		if err = sqlcAssign(&snapshot, v.DocumentSnapshot); err != nil {
			return err
		}
		if err = sqlcAssign(&segments, v.Segments); err != nil {
			return err
		}
		if err = sqlcAssign(&filters, v.GlobalFilters); err != nil {
			return err
		}
		if err = sqlcAssign(&title, v.Title); err != nil {
			return err
		}
		if err = sqlcAssign(&format, v.Format); err != nil {
			return err
		}
		if err = sqlcAssign(&quality, v.Quality); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return ErrNotFound
	}
	if !projectID.Valid && !admin && createdBy != viewer {
		return ErrNotFound
	}
	if !projectID.Valid && admin && createdBy != viewer {
		if _, enforce, err := workspaceTenant(ctx, viewer); err != nil {
			return err
		} else if enforce && !sameWorkspaceCreator(ctx, viewer, createdBy.String()) {
			return ErrNotFound
		}
	}
	if projectID.Valid {
		var projectOwner pgtype.UUID
		if err := func() error {
			v, err := sqlcQueries(s.db.Pool).ExportAccessValidateExportJobAccess2Args(ctx, projectID)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&projectOwner, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return ErrNotFound
		}
		workspace, enforce, err := workspaceTenant(ctx, viewer)
		if err != nil {
			return err
		}
		if enforce && projectOwner != viewer && !sameWorkspaceCreator(ctx, viewer, projectOwner.String()) {
			return ErrNotFound
		}
		if !admin {
			if _, err := s.ReadShared(ctx, viewer, projectID); err != nil {
				return err
			}
		} else if enforce && !workspace.Valid {
			return ErrNotFound
		}
	}
	var document Document
	var canonical bool
	var saved RenderSnapshot
	if len(snapshot) > 0 && json.Unmarshal(snapshot, &saved) == nil && saved.Document.Version != 0 {
		document, canonical = saved.Document, true
	} else if len(snapshot) > 0 && json.Unmarshal(snapshot, &document) == nil && document.Version != 0 {
		canonical = true
	}
	if !canonical {
		document, err = FromLegacy(title, format, quality, segments, filters)
		if err != nil {
			return err
		}
	}
	if err := s.ValidateExportSnapshotSources(ctx, viewer, document); err != nil {
		return err
	}
	if projectID.Valid && canonical {
		for _, overlay := range document.Overlays {
			if strings.TrimSpace(overlay.AssetID) == "" {
				continue
			}
			var exists bool
			if err := func() error {
				v, err := sqlcQueries(s.db.Pool).ExportAccessValidateExportJobAccess3Args(ctx, overlay.AssetID, projectID)
				if err != nil {
					return err
				}
				if err = sqlcAssign(&exists, v); err != nil {
					return err
				}
				return nil
			}(); err != nil || !exists {
				return fmt.Errorf("project asset unavailable")
			}
		}
	}
	return nil
}

// ValidateExportSnapshotJSON applies source and immutable asset checks to a saved snapshot.
func (s *Store) ValidateExportSnapshotJSON(ctx context.Context, viewer, projectID pgtype.UUID, raw []byte) error {
	var snapshot RenderSnapshot
	if len(raw) == 0 {
		return fmt.Errorf("immutable export snapshot unavailable")
	}
	var document Document
	if json.Unmarshal(raw, &snapshot) == nil && snapshot.Document.Version != 0 {
		document = snapshot.Document
	} else if err := json.Unmarshal(raw, &document); err != nil || document.Version == 0 {
		return fmt.Errorf("immutable export snapshot unavailable")
	}
	if err := s.ValidateExportSnapshotSources(ctx, viewer, document); err != nil {
		return err
	}
	for _, overlay := range document.Overlays {
		if overlay.AssetID == "" {
			continue
		}
		var exists bool
		if err := func() error {
			v, err := sqlcQueries(s.db.Pool).ExportAccessValidateExportSnapshotJSONArgs(ctx, overlay.AssetID, projectID)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&exists, v); err != nil {
				return err
			}
			return nil
		}(); err != nil || !exists {
			return fmt.Errorf("project asset unavailable")
		}
	}
	return nil
}
