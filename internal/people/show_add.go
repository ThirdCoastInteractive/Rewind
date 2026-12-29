package people

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

var ErrShowLinkInvalid = errors.New("choose an existing show or enter a new show name and valid role")
var ErrShowNameAmbiguous = errors.New("more than one creator has that show name; choose an existing show")

// AddShow adds one association without changing any existing role or home creator.
// Named creation reuses an exact title match and commits the creator and link together.
func (s *Store) AddShow(ctx context.Context, personID, showID, newName, role string, dryRun bool) (ShowLink, error) {
	person, err := parsePersonID(personID)
	if err != nil {
		return ShowLink{}, ErrUnknownPerson
	}
	showID = strings.TrimSpace(showID)
	name := strings.Join(strings.Fields(newName), " ")
	if (showID == "") == (name == "") || (utf8.RuneCountInString(name) > 120 || !utf8.ValidString(name) || strings.ContainsRune(name, 0)) {
		return ShowLink{}, ErrShowLinkInvalid
	}
	if strings.TrimSpace(role) == "" {
		role = RoleGuest
	}
	role, err = MigrateRole(role)
	if err != nil {
		return ShowLink{}, fmt.Errorf("%w: %v", ErrShowLinkInvalid, err)
	}
	var show pgtype.UUID
	if showID != "" {
		if err = show.Scan(showID); err != nil || !show.Valid {
			return ShowLink{}, ErrShowLinkInvalid
		}
	}
	pool := s.pool()
	if pool == nil {
		return ShowLink{}, ErrDatabaseUnavailable
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return ShowLink{}, err
	}
	defer tx.Rollback(ctx)
	var found pgtype.UUID
	if err = func() error {
		v, err := sqlcQueries(tx).ShowAddAddShowArgs(ctx, person)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&found, v); err != nil {
			return err
		}
		return nil
	}(); errors.Is(err, pgx.ErrNoRows) {
		return ShowLink{}, ErrUnknownPerson
	} else if err != nil {
		return ShowLink{}, err
	}
	if !show.Valid {
		// Serialize this explicit title only; never infer a publishing channel by name.
		if _, err = sqlcQueries(tx).ShowAddAddShow2Args(ctx, name); err != nil {
			return ShowLink{}, err
		}
		rows, err := sqlcQueries(tx).ShowAddAddShow3Args(ctx, name)
		if err != nil {
			return ShowLink{}, err
		}
		count := 0
		for _, sqlcRow := range rows {
			count++
			if err = sqlcAssign(&show, sqlcRow); err != nil {
				return ShowLink{}, err
			}
		}
		if err != nil {
			return ShowLink{}, err
		}
		if count > 1 {
			return ShowLink{}, ErrShowNameAmbiguous
		}
		if count == 0 {
			show = pgtype.UUID{Bytes: uuid.New(), Valid: true}
			if !dryRun {
				if err = sqlcQueries(tx).ShowAddAddShow4Args(ctx, show, name); err != nil {
					return ShowLink{}, err
				}
			}
		}
	}
	var personal bool
	if err = func() error {
		v, err := sqlcQueries(tx).ShowAddAddShow5Args(ctx, show)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&personal, v); err != nil {
			return err
		}
		return nil
	}(); err != nil {
		return ShowLink{}, err
	}
	if personal {
		return ShowLink{}, fmt.Errorf("%w: a personal creator cannot be a show", ErrShowLinkInvalid)
	}
	link := ShowLink{PersonID: person.String(), ShowCreatorID: show.String(), Role: role}
	if dryRun {
		return link, nil
	}
	tag, err := sqlcQueries(tx).ShowAddAddShow6Args(ctx, person, show, role)
	if err != nil {
		return ShowLink{}, err
	}
	if tag == 0 {
		var exists bool
		if err = func() error {
			v, err := sqlcQueries(tx).ShowAddAddShow7Args(ctx, show)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&exists, v); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return ShowLink{}, err
		}
		if !exists {
			return ShowLink{}, ErrShowNotFound
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return ShowLink{}, err
	}
	return link, nil
}
