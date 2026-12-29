package people

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/db"
)

// ErrDatabaseUnavailable is returned when a write is requested without a pool.
var ErrDatabaseUnavailable = errors.New("database unavailable")

// ErrWikiNotFound is returned when a merge cannot see the loser page.
var ErrWikiNotFound = errors.New("wiki page not found")

// ErrPersonNotFound is returned when a merge has no person to receive the alias.
var ErrPersonNotFound = errors.New("person not found for wiki slug")

// Store writes person/show links and wiki merges. Every write method takes
// dryRun and leaves the database unchanged when it is true.
type Store struct {
	db *db.DatabaseConnection
}

// NewStore binds a pool. A nil connection still serves dry runs.
func NewStore(dbc *db.DatabaseConnection) *Store {
	return &Store{db: dbc}
}

type beginQuery interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

func (s *Store) pool() beginQuery {
	if s == nil || s.db == nil || s.db.Pool == nil {
		return nil
	}
	return s.db.Pool
}

// LinkShow inserts one person_shows row. regular is stored as guest.
// The show id is show membership only and is not copied onto the home creator.
func (s *Store) LinkShow(ctx context.Context, personID, showCreatorID, role string, dryRun bool) (ShowLink, error) {
	migrated, err := MigrateRole(role)
	if err != nil {
		return ShowLink{}, err
	}
	link := ShowLink{PersonID: personID, ShowCreatorID: showCreatorID, Role: migrated}
	if err := ValidateShowLink(link); err != nil {
		return ShowLink{}, err
	}
	if err := s.requirePersonAndShow(ctx, personID, showCreatorID); err != nil {
		return ShowLink{}, err
	}
	if dryRun {
		return link, nil
	}
	pool := s.pool()
	if pool == nil {
		return ShowLink{}, ErrDatabaseUnavailable
	}
	person, show, err := parseIDs(personID, showCreatorID)
	if err != nil {
		return ShowLink{}, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return ShowLink{}, err
	}
	defer tx.Rollback(ctx)
	if err := sqlcQueries(tx).StoreLinkShowArgs(ctx, person, show, migrated); err != nil {
		return ShowLink{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ShowLink{}, err
	}
	return link, nil
}

// UnlinkShow removes one role. regular unlinks the migrated guest row.
func (s *Store) UnlinkShow(ctx context.Context, personID, showCreatorID, role string, dryRun bool) error {
	migrated, err := MigrateRole(role)
	if err != nil {
		return err
	}
	link := ShowLink{PersonID: personID, ShowCreatorID: showCreatorID, Role: migrated}
	if err := ValidateShowLink(link); err != nil {
		return err
	}
	if err := s.requirePersonAndShow(ctx, personID, showCreatorID); err != nil {
		return err
	}
	if dryRun {
		return nil
	}
	pool := s.pool()
	if pool == nil {
		return ErrDatabaseUnavailable
	}
	person, show, err := parseIDs(personID, showCreatorID)
	if err != nil {
		return err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := sqlcQueries(tx).StoreUnlinkShowArgs(ctx, person, show, migrated); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// MergeResult describes folding loser slug into keeper slug.
// The loser page is archived and kept. Deleted is always false.
type MergeResult struct {
	FromSlug string
	IntoSlug string
	Alias    string
	Archived bool
	Deleted  bool
	DryRun   bool
	PersonID string
}

// Merge archives creator/<fromSlug>, keeps the row, and adds the loser title
// as an alias on the person who owns creator/<intoSlug>.
func (s *Store) Merge(ctx context.Context, fromSlug, intoSlug string, dryRun bool) (MergeResult, error) {
	fromSlug = Slug(fromSlug)
	intoSlug = Slug(intoSlug)
	if fromSlug == "" || intoSlug == "" {
		return MergeResult{}, errors.New("slug required")
	}
	if fromSlug == intoSlug {
		return MergeResult{}, errors.New("cannot merge a page into itself")
	}
	title := ""
	if pool := s.pool(); pool != nil {
		err := func() error {
			v, err := sqlcQueries(pool).StoreMergeArgs(ctx, WikiTree, fromSlug)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&title, v); err != nil {
				return err
			}
			return nil
		}()
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return MergeResult{}, err
		}
		if errors.Is(err, pgx.ErrNoRows) {
			title = ""
		}
	}
	result := describeMerge(fromSlug, intoSlug, title)
	result.DryRun = dryRun
	if dryRun {
		return result, nil
	}
	pool := s.pool()
	if pool == nil {
		return MergeResult{}, ErrDatabaseUnavailable
	}
	return mergeWrite(ctx, pool, result)
}

func describeMerge(fromSlug, intoSlug, fromTitle string) MergeResult {
	alias := NormalizeName(fromTitle)
	if alias == "" {
		alias = fromSlug
	}
	return MergeResult{
		FromSlug: fromSlug,
		IntoSlug: intoSlug,
		Alias:    alias,
		Archived: true,
		Deleted:  false,
	}
}

func mergeWrite(ctx context.Context, pool beginQuery, result MergeResult) (MergeResult, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return MergeResult{}, err
	}
	defer tx.Rollback(ctx)

	rows, err := sqlcQueries(tx).StoreMergeWriteArgs(ctx, WikiTree, result.FromSlug)
	if err != nil {
		return MergeResult{}, err
	}
	var title string
	n := 0
	for _, sqlcRow := range rows {
		var got string
		if err := sqlcAssign(&got, sqlcRow); err != nil {
			return MergeResult{}, err
		}
		n++
		if title == "" {
			title = got
		}
	}
	if err := err; err != nil {
		return MergeResult{}, err
	}
	if n == 0 {
		return MergeResult{}, fmt.Errorf("%w: creator/%s", ErrWikiNotFound, result.FromSlug)
	}
	if alias := NormalizeName(title); alias != "" {
		result.Alias = alias
	}

	var intoTitle string
	err = func() error {
		v, err := sqlcQueries(tx).StoreMergeWrite2Args(ctx, WikiTree, result.IntoSlug)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&intoTitle, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		intoTitle = ""
	} else if err != nil {
		return MergeResult{}, err
	}

	var personID string
	err = func() error {
		v, err := sqlcQueries(tx).StoreMergeWrite3Args(ctx, result.IntoSlug, WikiTree, intoTitle)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&personID, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return MergeResult{}, fmt.Errorf("%w: creator/%s", ErrPersonNotFound, result.IntoSlug)
	}
	if err != nil {
		return MergeResult{}, err
	}
	result.PersonID = personID
	parsedID, err := uuid.Parse(personID)
	if err != nil {
		return MergeResult{}, fmt.Errorf("person id: %w", err)
	}

	var locked string
	err = func() error {
		v, err := sqlcQueries(tx).StoreMergeWrite4Args(ctx, parsedID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&locked, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return MergeResult{}, fmt.Errorf("%w: creator/%s", ErrPersonNotFound, result.IntoSlug)
	}
	if err != nil {
		return MergeResult{}, err
	}
	aliases, err := loadAliases(ctx, tx, parsedID)
	if err != nil {
		return MergeResult{}, err
	}
	aliases = appendAlias(aliases, result.Alias)
	if err := replaceAliases(ctx, tx, parsedID, aliases); err != nil {
		return MergeResult{}, err
	}
	err = sqlcQueries(tx).StoreMergeWrite5Args(ctx, parsedID, result.FromSlug, result.IntoSlug)
	if err != nil {
		return MergeResult{}, err
	}

	err = sqlcQueries(tx).StoreMergeWrite6Args(ctx, parsedID, WikiTree, result.IntoSlug)
	if err != nil {
		return MergeResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return MergeResult{}, err
	}
	result.Archived = true
	result.Deleted = false
	result.DryRun = false
	return result, nil
}

// requirePersonAndShow checks both ids when a pool is available.
// A nil pool leaves the caller's dry-run path unchanged.
func (s *Store) requirePersonAndShow(ctx context.Context, personID, showCreatorID string) error {
	pool := s.pool()
	if pool == nil {
		return nil
	}
	person, show, err := parseIDs(personID, showCreatorID)
	if err != nil {
		return err
	}
	var personOK, showOK bool
	err = func() error {
		v, err := sqlcQueries(pool).StoreRequirePersonAndShowArgs(ctx, person, show)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&personOK, v.Exists); err != nil {
			return err
		}
		if err = sqlcAssign(&showOK, v.Exists_2); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return err
	}
	if !personOK {
		return ErrUnknownPerson
	}
	if !showOK {
		return ErrShowNotFound
	}
	return nil
}

func parseIDs(personID, showCreatorID string) (uuid.UUID, uuid.UUID, error) {
	person, err := uuid.Parse(strings.TrimSpace(personID))
	if err != nil {
		return uuid.UUID{}, uuid.UUID{}, fmt.Errorf("person id: %w", err)
	}
	show, err := uuid.Parse(strings.TrimSpace(showCreatorID))
	if err != nil {
		return uuid.UUID{}, uuid.UUID{}, fmt.Errorf("show creator id: %w", err)
	}
	return person, show, nil
}
