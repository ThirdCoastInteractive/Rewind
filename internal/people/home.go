package people

import (
	"context"
	"errors"
)

// validateHomeCreator refuses a missing creator and a creator already used as
// a show. Show membership is person_shows, not the home creator column.
func validateHomeCreator(isCreator, isShow bool) error {
	if !isCreator {
		return errors.New("creator not found")
	}
	if isShow {
		return errors.New("home creator cannot be a show")
	}
	return nil
}

// SetHomeCreator sets the optional home creator when the caller passes one.
// A show id is refused. dryRun writes nothing. Linking a wiki page does not
// call this.
func (s *Store) SetHomeCreator(ctx context.Context, personID, creatorID string, dryRun bool) error {
	person, err := parsePersonID(personID)
	if err != nil {
		return err
	}
	creator, err := optionalUUIDArg(creatorID, "creator id")
	if err != nil || !creator.Valid {
		if err != nil {
			return err
		}
		return errors.New("creator id: required")
	}
	pool := s.pool()
	if pool == nil {
		if dryRun {
			return nil
		}
		return ErrDatabaseUnavailable
	}
	var isCreator, isShow bool
	err = func() error {
		v, err := sqlcQueries(pool).HomeSetHomeCreatorArgs(ctx, creator)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&isCreator, v.Exists); err != nil {
			return err
		}
		if err = sqlcAssign(&isShow, v.Column2); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return err
	}
	if err := validateHomeCreator(isCreator, isShow); err != nil {
		return err
	}
	var found bool
	err = func() error {
		v, err := sqlcQueries(pool).HomeSetHomeCreator2Args(ctx, person)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&found, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return err
	}
	if !found {
		return ErrUnknownPerson
	}
	if dryRun {
		return nil
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := sqlcQueries(tx).HomeSetHomeCreator3Args(ctx, person, creator)
	if err != nil {
		return err
	}
	if tag == 0 {
		return ErrUnknownPerson
	}
	return tx.Commit(ctx)
}
