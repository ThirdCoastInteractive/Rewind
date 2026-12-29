package stitch

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

var (
	// ErrSelfParent rejects a project whose parent is itself.
	ErrSelfParent = errors.New("stitch project cannot be its own parent")
	// ErrParentNotFound is a missing parent or a parent owned by someone else.
	ErrParentNotFound     = errors.New("parent stitch project not found")
	errStoreUnavailable   = errors.New("stitch store is unavailable")
	errProjectRequired    = errors.New("stitch project is required")
	errParentIDInvalid    = errors.New("parent project id is invalid")
	errYouTubeWhitespace  = errors.New("youtube video id must not contain whitespace")
	errYouTubeVideoIDChar = errors.New("youtube video id must match [A-Za-z0-9_-]")
)

// youtubeVideoIDRe is the accepted YouTube id alphabet. Eleven characters is typical.
var youtubeVideoIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// NormalizeYouTubeVideoID accepts a YouTube video id. Nil or empty clears.
// Whitespace and characters outside [A-Za-z0-9_-] are rejected. Eleven
// characters is typical; length is not fixed.
func NormalizeYouTubeVideoID(id *string) (*string, error) {
	if id == nil || *id == "" {
		return nil, nil
	}
	if strings.ContainsFunc(*id, unicode.IsSpace) {
		return nil, errYouTubeWhitespace
	}
	if !youtubeVideoIDRe.MatchString(*id) {
		return nil, errYouTubeVideoIDChar
	}
	value := *id
	return &value, nil
}

func validateParentLink(project pgtype.UUID, parent *pgtype.UUID) error {
	if !project.Valid {
		return errProjectRequired
	}
	if parent == nil {
		return nil
	}
	if !parent.Valid {
		return errParentIDInvalid
	}
	if sameID(project, *parent) {
		return ErrSelfParent
	}
	return nil
}

func parentOwnedBy(owner, parentOwner pgtype.UUID, found bool) error {
	if !found || !sameID(owner, parentOwner) {
		return ErrParentNotFound
	}
	return nil
}

// SetParent sets or clears parent_project_id for an owned project.
// A nil parent clears. The parent must belong to the same owner and must not
// be the project itself. Safe to call after a teaser row exists.
func (s *Store) SetParent(ctx context.Context, owner, project pgtype.UUID, parent *pgtype.UUID) error {
	if err := validateParentLink(project, parent); err != nil {
		return err
	}
	if s == nil || s.db == nil {
		return errStoreUnavailable
	}
	owner, err := s.ResolveOwner(ctx, owner, project)
	if err != nil {
		return err
	}
	var parentID pgtype.UUID
	if parent != nil {
		parentID = *parent
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var createdBy pgtype.UUID
	err = func() error {
		v, err := sqlcQueries(tx).LockProjectOwnerArgs(ctx, project)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&createdBy, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !sameID(createdBy, owner)) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if parentID.Valid {
		var parentOwner pgtype.UUID
		err = func() error {
			v, err := sqlcQueries(tx).ParentOwnerArgs(ctx, parentID)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&parentOwner, v); err != nil {
				return err
			}
			return nil
		}()
		if errors.Is(err, pgx.ErrNoRows) {
			return parentOwnedBy(owner, parentOwner, false)
		}
		if err != nil {
			return err
		}
		if err = parentOwnedBy(owner, parentOwner, true); err != nil {
			return err
		}
	}
	tag, err := sqlcQueries(tx).SetParentArgs(ctx, project, owner, parentID)
	if err != nil {
		if db.IsForeignKeyViolationErr(err) {
			return ErrParentNotFound
		}
		return err
	}
	if tag == 0 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}

// SetYouTubeID sets or clears youtube_video_id. A nil or empty id clears.
func (s *Store) SetYouTubeID(ctx context.Context, owner, project pgtype.UUID, youtubeID *string) error {
	normalized, err := NormalizeYouTubeVideoID(youtubeID)
	if err != nil {
		return err
	}
	if !project.Valid {
		return errProjectRequired
	}
	if s == nil || s.db == nil {
		return errStoreUnavailable
	}
	owner, err = s.ResolveOwner(ctx, owner, project)
	if err != nil {
		return err
	}
	tag, err := sqlcQueries(s.db).SetYouTubeIDArgs(ctx, project, owner, normalized)
	if err != nil {
		return err
	}
	if tag == 0 {
		return ErrNotFound
	}
	return nil
}
