package stitch

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func sameID(a, b pgtype.UUID) bool {
	return a.Valid && b.Valid && a.Bytes == b.Bytes
}

// ActingOwnerID is the project creator when the viewer owns the project,
// holds an editor grant, or is an admin. A workspace match is not a grant.
func ActingOwnerID(viewer, createdBy pgtype.UUID, editor, admin bool) (pgtype.UUID, error) {
	if !viewer.Valid || !createdBy.Valid {
		return pgtype.UUID{}, ErrNotFound
	}
	if viewer.Bytes == createdBy.Bytes || editor || admin {
		return createdBy, nil
	}
	return pgtype.UUID{}, ErrNotFound
}

// ErrNoAccess means the project row exists and this viewer may not open it.
// It is not a missing project. ResolveOwner still returns ErrNotFound for writes.
var ErrNoAccess = errors.New("you do not have access to this stitch project")

const (
	projectMissingMessage = "This stitch project is missing."
	projectAccessMessage  = "You do not have access to this stitch project."
	projectLoadMessage    = "The stitch project could not be loaded."
	previewLoadMessage    = "The preview could not be loaded."
)

// OpenState is the editor page result after a row lookup and a shared read.
type OpenState string

const (
	OpenOK       OpenState = "ok"
	OpenMissing  OpenState = "missing"
	OpenNoAccess OpenState = "access"
	OpenError    OpenState = "error"
)

// EditorReadOnly is the stitch editor view-only decision.
// Owners, editor grants, and admins can edit. Anyone else stays view-only.
func EditorReadOnly(viewer, createdBy pgtype.UUID, editor, admin bool) bool {
	_, err := ActingOwnerID(viewer, createdBy, editor, admin)
	return err != nil
}

// ViewOwnerID is the project creator when the viewer may look, including a
// view-only viewer. Owners, editor grants, and admins may look. So may a
// same-workspace viewer, and any viewer when workspace enforcement is off.
// A missing creator is ErrNotFound. Denial is ErrNoAccess, not a missing row.
func ViewOwnerID(viewer, createdBy pgtype.UUID, editor, admin, enforce, sameWorkspace bool) (pgtype.UUID, error) {
	if !createdBy.Valid {
		return pgtype.UUID{}, ErrNotFound
	}
	if !viewer.Valid {
		return pgtype.UUID{}, ErrNoAccess
	}
	if _, err := ActingOwnerID(viewer, createdBy, editor, admin); err == nil {
		return createdBy, nil
	}
	if !enforce || sameWorkspace {
		return createdBy, nil
	}
	return pgtype.UUID{}, ErrNoAccess
}

// ClassifyOpen separates a missing row, a viewer who may not look, and a real
// load failure. ErrNotFound after the row is known to exist is no access:
// that sentinel also means "not an editor" on the write path.
func ClassifyOpen(rowExists bool, err error) (OpenState, string) {
	if !rowExists {
		return OpenMissing, projectMissingMessage
	}
	if err == nil {
		return OpenOK, ""
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNoAccess) {
		return OpenNoAccess, projectAccessMessage
	}
	if msg := SafeClientMessage(err); msg != "" {
		return OpenError, msg
	}
	return OpenError, projectLoadMessage
}

// PreviewClientMessage is the live-preview failure after the project was read.
// ErrNotFound from using the viewer id as the owner must not clear the timeline
// or claim the project is missing.
func PreviewClientMessage(err error) (message string, clearTimeline bool) {
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrNoAccess) {
		return "", false
	}
	if msg := SafeClientMessage(err); msg != "" {
		return msg, true
	}
	return previewLoadMessage, true
}

// SafeClientMessage returns err's text when it is already a client-facing
// stitch or validation error. Database failures stay hidden.
func SafeClientMessage(err error) string {
	if err == nil {
		return ""
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) || errors.Is(err, pgx.ErrNoRows) {
		return ""
	}
	msg := err.Error()
	if strings.TrimSpace(msg) == "" || strings.Contains(strings.ToLower(msg), "stitch project not found") || strings.Contains(msg, "SQLSTATE") {
		return ""
	}
	return msg
}

// ValidateEditorGrantTarget rejects grants to the owner or the caller.
func ValidateEditorGrantTarget(caller, owner, target pgtype.UUID) error {
	if !sameID(caller, caller) || !sameID(owner, owner) || !sameID(target, target) || sameID(target, caller) || sameID(target, owner) {
		return fmt.Errorf("cannot grant editor access to yourself or the project owner")
	}
	return nil
}

// ResolveOwner returns the project creator for an owner, an editor grant, or
// an admin (users.role = admin). A missing project and a non-admin without a
// grant are both ErrNotFound. Admin act-as does not change created_by.
func (s *Store) ResolveOwner(ctx context.Context, viewer, project pgtype.UUID) (pgtype.UUID, error) {
	if s == nil || s.db == nil {
		return pgtype.UUID{}, ErrNotFound
	}
	q := s.db.Queries(ctx)
	createdBy, err := q.StitchProjectCreatedBy(ctx, project)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, ErrNotFound
		}
		return pgtype.UUID{}, err
	}
	editor := false
	admin := false
	if !sameID(viewer, createdBy) {
		editor, err = q.HasStitchEditorGrant(ctx, &db.HasStitchEditorGrantParams{ProjectID: project, UserID: viewer})
		if err != nil {
			return pgtype.UUID{}, err
		}
		if !editor {
			admin, err = viewerIsAdmin(ctx, q, viewer)
			if err != nil {
				return pgtype.UUID{}, err
			}
		}
	}
	return ActingOwnerID(viewer, createdBy, editor, admin)
}

// ResolveViewOwner is the project creator for a viewer who may look.
// ResolveOwner remains the write check and still returns ErrNotFound for a
// view-only viewer. A missing row stays ErrNotFound. Denial is ErrNoAccess.
func (s *Store) ResolveViewOwner(ctx context.Context, viewer, project pgtype.UUID) (pgtype.UUID, error) {
	if s == nil || s.db == nil {
		return pgtype.UUID{}, ErrNotFound
	}
	owner, err := s.ResolveOwner(ctx, viewer, project)
	if err == nil || !errors.Is(err, ErrNotFound) {
		return owner, err
	}
	createdBy, lookupErr := s.db.Queries(ctx).StitchProjectCreatedBy(ctx, project)
	if lookupErr != nil {
		if errors.Is(lookupErr, pgx.ErrNoRows) {
			return pgtype.UUID{}, ErrNotFound
		}
		return pgtype.UUID{}, lookupErr
	}
	_, enforce, tenantErr := workspaceTenant(ctx, viewer)
	if tenantErr != nil {
		return pgtype.UUID{}, tenantErr
	}
	same := enforce && sameWorkspaceCreator(ctx, viewer, createdBy.String())
	return ViewOwnerID(viewer, createdBy, false, false, enforce, same)
}

func viewerIsAdmin(ctx context.Context, q *db.Queries, viewer pgtype.UUID) (bool, error) {
	if q == nil || !viewer.Valid {
		return false, nil
	}
	user, err := q.SelectUserByID(ctx, viewer)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return user != nil && user.Role == db.UserRoleAdmin, nil
}
