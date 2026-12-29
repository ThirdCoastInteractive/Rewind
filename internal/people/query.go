package people

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// ErrUnknownPerson is returned when an id is not a visible person.
var ErrUnknownPerson = errors.New("person not found")

// ErrShowNotFound is returned when a show creator id is not a creator.
var ErrShowNotFound = errors.New("show not found")

// ErrEmptyName is returned when a write is asked to store a blank name.
var ErrEmptyName = errors.New("empty name")

// ListFilter selects people. Hidden and merged rows are skipped unless the
// matching flag is set. ShowCreatorID and Role narrow the roster when set.
type ListFilter struct {
	ID            string
	Name          string
	ShowCreatorID string
	Role          string
	IncludeHidden bool
	IncludeMerged bool
}

const listPeopleSQL = `
SELECT p.id::text, p.name, ` + personAliasJSON + `, coalesce(p.wiki_tree, ''), coalesce(p.wiki_slug, ''),
       coalesce(p.creator_id::text, ''), p.hidden, coalesce(p.merged_into::text, ''),
       coalesce(h.person_id::text, ''), coalesce(h.show_creator_id::text, ''),
       coalesce(show.name, ''), coalesce(h.role, '')
FROM people p
LEFT JOIN person_shows h ON h.person_id = p.id
    AND ($3::text = '' OR h.role = $3)
LEFT JOIN creators show ON show.id = h.show_creator_id
WHERE ($1::uuid IS NULL OR p.id = $1)
  AND ($4::bool OR NOT p.hidden)
  AND ($5::bool OR p.merged_into IS NULL)
  AND (
        $2::uuid IS NULL
        OR EXISTS (
            SELECT 1 FROM person_shows f
            WHERE f.person_id = p.id
              AND f.show_creator_id = $2
              AND ($3::text = '' OR f.role = $3)
        )
      )
ORDER BY lower(p.name), p.id, lower(coalesce(show.name, '')), coalesce(h.role, '')
`

// List returns people and their show roles. Name is a case-insensitive
// substring of the person name or an alias, including offensive aliases.
func (s *Store) List(ctx context.Context, filter ListFilter) ([]Person, error) {
	pool := s.pool()
	if pool == nil {
		return nil, ErrDatabaseUnavailable
	}
	role := ""
	if strings.TrimSpace(filter.Role) != "" {
		migrated, err := MigrateRole(filter.Role)
		if err != nil {
			return nil, err
		}
		role = migrated
	}
	personID, err := optionalUUIDArg(filter.ID, "person id")
	if err != nil {
		return nil, err
	}
	showID, err := optionalUUIDArg(filter.ShowCreatorID, "show creator id")
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, listPeopleSQL, personID, showID, role, filter.IncludeHidden, filter.IncludeMerged)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	people, err := groupPeopleRows(rows)
	if err != nil {
		return nil, err
	}
	return filterByName(people, filter.Name), nil
}

// Get loads one visible person. An unknown id is person not found.
func (s *Store) Get(ctx context.Context, id string) (Person, error) {
	list, err := s.List(ctx, ListFilter{ID: id})
	if err != nil {
		return Person{}, err
	}
	if len(list) == 0 {
		return Person{}, ErrUnknownPerson
	}
	return list[0], nil
}

// CreatorPages loads creator-tree wiki hits for Decide.
func (s *Store) CreatorPages(ctx context.Context) ([]WikiHit, error) {
	pool := s.pool()
	if pool == nil {
		return nil, ErrDatabaseUnavailable
	}
	rows, err := sqlcQueries(pool).CreatorWiki(ctx)
	if err != nil {
		return nil, err
	}
	var out []WikiHit
	for _, sqlcRow := range rows {
		var hit WikiHit
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&hit.Tree, sqlcRow.Tree); err != nil {
				return err
			}
			if err := sqlcAssign(&hit.Slug, sqlcRow.Slug); err != nil {
				return err
			}
			if err := sqlcAssign(&hit.Title, sqlcRow.Title); err != nil {
				return err
			}
			if err := sqlcAssign(&hit.CreatorID, sqlcRow.Coalesce); err != nil {
				return err
			}
			if err := sqlcAssign(&hit.PersonID, sqlcRow.Coalesce_2); err != nil {
				return err
			}
			if err := sqlcAssign(&hit.Status, sqlcRow.Status); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		out = append(out, hit)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Create inserts one person. The caller has already decided this is a create.
// dryRun returns the row it would insert and writes nothing.
func (s *Store) Create(ctx context.Context, name string, aliases []string, dryRun bool) (Person, error) {
	name = NormalizeName(name)
	if name == "" {
		return Person{}, ErrEmptyName
	}
	aliases = cleanAliases(aliases)
	person := Person{Name: name, Aliases: aliasRecords(aliases), WikiTree: WikiTree}
	if dryRun {
		return person, nil
	}
	pool := s.pool()
	if pool == nil {
		return Person{}, ErrDatabaseUnavailable
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return Person{}, err
	}
	defer tx.Rollback(ctx)
	err = func() error {
		v, err := sqlcQueries(tx).QueryCreateArgs(ctx, name)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&person.ID, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&person.Name, v.Name); err != nil {
			return err
		}
		if err = sqlcAssign(&person.WikiTree, v.WikiTree); err != nil {
			return err
		}
		if err = sqlcAssign(&person.WikiSlug, v.WikiSlug); err != nil {
			return err
		}
		if err = sqlcAssign(&person.CreatorID, v.Coalesce); err != nil {
			return err
		}
		if err = sqlcAssign(&person.Hidden, v.Hidden); err != nil {
			return err
		}
		if err = sqlcAssign(&person.MergedInto, v.Coalesce_2); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return Person{}, err
	}
	person.Aliases = aliasRecords(aliases)
	parsed, err := parsePersonID(person.ID)
	if err != nil {
		return Person{}, err
	}
	if err := replaceAliases(ctx, tx, parsed, person.Aliases); err != nil {
		return Person{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Person{}, err
	}
	return person, nil
}

// Update changes the name and/or appends aliases. A blank name is an error.
// An unknown id is person not found. dryRun writes nothing.
func (s *Store) Update(ctx context.Context, id string, name *string, addAliases []string, dryRun bool) (Person, error) {
	parsed, err := parsePersonID(id)
	if err != nil {
		return Person{}, err
	}
	if dryRun || (name == nil && len(cleanAliases(addAliases)) == 0) {
		current, err := s.Get(ctx, id)
		if err != nil {
			return Person{}, err
		}
		next := current
		if name != nil {
			renamed := NormalizeName(*name)
			if renamed == "" {
				return Person{}, ErrEmptyName
			}
			next.Name = renamed
		}
		for _, alias := range addAliases {
			next.Aliases = appendAlias(next.Aliases, alias)
		}
		if next.Aliases == nil {
			next.Aliases = []Alias{}
		}
		return next, nil
	}
	pool := s.pool()
	if pool == nil {
		return Person{}, ErrDatabaseUnavailable
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return Person{}, err
	}
	defer tx.Rollback(ctx)
	var next Person
	err = func() error {
		v, err := sqlcQueries(tx).QueryUpdateArgs(ctx, parsed)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&next.ID, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&next.Name, v.Name); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return Person{}, ErrUnknownPerson
	}
	if err != nil {
		return Person{}, err
	}
	next.Aliases, err = loadAliases(ctx, tx, parsed)
	if err != nil {
		return Person{}, err
	}
	if name != nil {
		renamed := NormalizeName(*name)
		if renamed == "" {
			return Person{}, ErrEmptyName
		}
		next.Name = renamed
	}
	for _, alias := range addAliases {
		next.Aliases = appendAlias(next.Aliases, alias)
	}
	if next.Aliases == nil {
		next.Aliases = []Alias{}
	}
	tag, err := sqlcQueries(tx).QueryUpdate2Args(ctx, parsed, next.Name)
	if err != nil {
		return Person{}, err
	}
	if tag == 0 {
		return Person{}, ErrUnknownPerson
	}
	if err := replaceAliases(ctx, tx, parsed, next.Aliases); err != nil {
		return Person{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Person{}, err
	}
	return s.Get(ctx, id)
}

// LinkWiki points the person at a creator-tree page and sets that page's
// person_id. It does not copy the page's creator onto the person. A show
// page stays a show. An unknown page is wiki page not found.
func (s *Store) LinkWiki(ctx context.Context, personID, slug string, dryRun bool) error {
	slug = Slug(slug)
	if slug == "" {
		return errors.New("wiki slug required")
	}
	parsed, err := parsePersonID(personID)
	if err != nil {
		return err
	}
	pool := s.pool()
	if pool == nil {
		if dryRun {
			return nil
		}
		return ErrDatabaseUnavailable
	}
	var found string
	err = func() error {
		v, err := sqlcQueries(pool).QueryLinkWikiArgs(ctx, parsed)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&found, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnknownPerson
	}
	if err != nil {
		return err
	}
	var pageSlug string
	err = func() error {
		v, err := sqlcQueries(pool).QueryLinkWiki2Args(ctx, WikiTree, slug)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&pageSlug, v); err != nil {
			return err
		}
		return nil
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrWikiNotFound
	}
	if err != nil {
		return err
	}
	if dryRun {
		return nil
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := sqlcQueries(tx).QueryLinkWiki3Args(ctx, parsed, slug); err != nil {
		return err
	}
	if err := sqlcQueries(tx).QueryLinkWiki4Args(ctx, parsed, WikiTree, slug); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func optionalUUIDArg(raw, label string) (pgtype.UUID, error) {
	var id pgtype.UUID
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return id, nil
	}
	if err := id.Scan(raw); err != nil || !id.Valid {
		return pgtype.UUID{}, fmt.Errorf("%s: %w", label, err)
	}
	return id, nil
}

func parsePersonID(raw string) (pgtype.UUID, error) {
	id, err := optionalUUIDArg(raw, "person id")
	if err != nil {
		return pgtype.UUID{}, err
	}
	if !id.Valid {
		return pgtype.UUID{}, fmt.Errorf("person id: %w", errors.New("required"))
	}
	return id, nil
}

type personRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

func groupPeopleRows(rows personRows) ([]Person, error) {
	var out []Person
	index := map[string]int{}
	for rows.Next() {
		var person Person
		var showPerson, showID, showName, role string
		var rawAliases string
		if err := rows.Scan(
			&person.ID, &person.Name, &rawAliases, &person.WikiTree, &person.WikiSlug,
			&person.CreatorID, &person.Hidden, &person.MergedInto,
			&showPerson, &showID, &showName, &role,
		); err != nil {
			return nil, err
		}
		aliases, err := decodeAliases(rawAliases)
		if err != nil {
			return nil, err
		}
		person.Aliases = aliases
		i, ok := index[person.ID]
		if !ok {
			out = append(out, person)
			i = len(out) - 1
			index[person.ID] = i
		}
		if showID == "" {
			continue
		}
		out[i].Shows = append(out[i].Shows, ShowLink{
			PersonID:      person.ID,
			ShowCreatorID: showID,
			ShowName:      showName,
			Role:          role,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func filterByName(people []Person, name string) []Person {
	name = strings.ToLower(NormalizeName(name))
	if name == "" {
		return people
	}
	out := make([]Person, 0, len(people))
	for _, person := range people {
		if strings.Contains(strings.ToLower(person.Name), name) {
			out = append(out, person)
			continue
		}
		matched := false
		for _, alias := range person.Aliases {
			if strings.Contains(strings.ToLower(alias.Name), name) {
				matched = true
				break
			}
		}
		if matched {
			out = append(out, person)
		}
	}
	return out
}

func cleanAliases(aliases []string) []string {
	var out []string
	for _, alias := range aliases {
		out = appendAliasName(out, alias)
	}
	if out == nil {
		return []string{}
	}
	return out
}
