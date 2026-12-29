package stitch

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// ReadShared returns a validated snapshot without enabling/migrating the
// original project. Every source is checked at this common service boundary.
func (s *Store) ReadShared(ctx context.Context, viewer, project pgtype.UUID) (Snapshot, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback(ctx)
	return s.sharedSnapshot(ctx, tx, viewer, project)
}

// ValidateViewerWorkspace binds an HTTP active tenant to the same trusted
// workspace used by service callers, including projects with no sources.
func ValidateViewerWorkspace(ctx context.Context, viewer, active pgtype.UUID) error {
	tenant, enforce, err := workspaceTenant(ctx, viewer)
	if err != nil {
		return err
	}
	if enforce && (!active.Valid || active != tenant) {
		return ErrNotFound
	}
	return nil
}

func (s *Store) sharedSnapshot(ctx context.Context, tx pgx.Tx, viewer, project pgtype.UUID) (Snapshot, error) {
	var owner pgtype.UUID
	if err := func() error {
		v, err := sqlcQueries(tx).SharingSharedSnapshotArgs(ctx, project)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&owner, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return Snapshot{}, ErrNotFound
	}
	_, enforce, err := workspaceTenant(ctx, viewer)
	if err != nil {
		return Snapshot{}, err
	}
	if enforce && owner != viewer && !sameWorkspaceCreator(ctx, viewer, owner.String()) {
		granted, gerr := db.New(tx).HasStitchEditorGrant(ctx, &db.HasStitchEditorGrantParams{ProjectID: project, UserID: viewer})
		if gerr != nil {
			return Snapshot{}, gerr
		}
		if !granted {
			return Snapshot{}, ErrNotFound
		}
	}
	snap, _, _, err := s.snapshot(ctx, tx, owner, project, false)
	if err != nil {
		return snap, err
	}
	if !snap.Enabled {
		var title, format, quality string
		var segments, filters []byte
		if err := func() error {
			v, err := sqlcQueries(tx).SharingSharedSnapshot2Args(ctx, project)
			if err != nil {
				return err
			}
			if v == nil {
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
			if err = sqlcAssign(&segments, v.Segments); err != nil {
				return err
			}
			if err = sqlcAssign(&filters, v.GlobalFilters); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return snap, err
		}
		snap.Document, err = FromLegacy(title, format, quality, segments, filters)
		if err != nil {
			return snap, err
		}
	}
	snap.Document, err = validateSources(ctx, tx, viewer, snap.Document)
	if err != nil {
		return Snapshot{}, err
	}
	// Project asset references must belong to this project, even on reads.
	for _, overlay := range snap.Document.Overlays {
		if overlay.AssetID == "" {
			continue
		}
		var exists bool
		if err := func() error {
			v, err := sqlcQueries(tx).SharingSharedSnapshot3Args(ctx, overlay.AssetID, project)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&exists, v); err != nil {
				return err
			}
			return nil
		}(); err != nil || !exists {
			return Snapshot{}, fmt.Errorf("project asset unavailable")
		}
	}
	return snap, nil
}

// CopyShared duplicates creative state and immutable asset references only.
// It does not copy media bytes, exports, history, folders, or credentials.
func (s *Store) CopyShared(ctx context.Context, viewer, project pgtype.UUID) (pgtype.UUID, error) {
	return s.CopySharedBy(ctx, viewer, project, "manual")
}

func (s *Store) CopySharedBy(ctx context.Context, viewer, project pgtype.UUID, creator string) (pgtype.UUID, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return pgtype.UUID{}, err
	}
	defer tx.Rollback(ctx)
	snap, err := s.sharedSnapshot(ctx, tx, viewer, project)
	if err != nil {
		return pgtype.UUID{}, err
	}
	snap.Document.Title += " (copy)"
	raw, err := json.Marshal(snap.Document)
	if err != nil {
		return pgtype.UUID{}, err
	}
	id, err := db.New(tx).CreateStitchProject(ctx, &db.CreateStitchProjectParams{CreatedBy: viewer, Title: snap.Document.Title, Document: raw})
	if err != nil {
		return id, err
	}
	if creator != "" && creator != "manual" {
		if err = db.New(tx).SetStitchProjectAgent(ctx, &db.SetStitchProjectAgentParams{ID: id, CreatedByAgent: creator}); err != nil {
			return id, err
		}
	}
	remapped := map[string]string{}
	for i := range snap.Document.Overlays {
		overlay := &snap.Document.Overlays[i]
		if overlay.AssetID == "" {
			continue
		}
		if mapped, ok := remapped[overlay.AssetID]; ok {
			overlay.AssetID = mapped
			continue
		}
		var asset pgtype.UUID
		err = tx.QueryRow(ctx, `INSERT INTO stitch_assets(project_id,owner_id,hash,path,mime,width,height,size) SELECT $1,$2,hash,path,mime,width,height,size FROM stitch_assets WHERE id::text=$3 AND project_id=$4 RETURNING id`, id, viewer, overlay.AssetID, project).Scan(&asset)
		if err != nil {
			return pgtype.UUID{}, err
		}
		remapped[overlay.AssetID] = asset.String()
		overlay.AssetID = asset.String()
	}
	raw, err = json.Marshal(snap.Document)
	if err != nil {
		return pgtype.UUID{}, err
	}
	if err = sqlcQueries(tx).SharingCopyShared2Args(ctx, raw, snap.Description, snap.Tags, id); err != nil {
		return pgtype.UUID{}, err
	}
	if err = db.New(tx).SetStitchForkedFrom(ctx, &db.SetStitchForkedFromParams{ForkedFrom: project, ID: id}); err != nil {
		return pgtype.UUID{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return pgtype.UUID{}, err
	}
	NoteProjectChange(ctx, s.db, id, true)
	return id, nil
}
