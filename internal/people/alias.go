package people

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/db"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

// ErrAliasNotFound is returned when the alias is not stored on that person.
var ErrAliasNotFound = errors.New("alias not found")

// personAliasJSON is the alias objects for a people row aliased as p.
// Offensive names stay in the list.
const personAliasJSON = `COALESCE((SELECT jsonb_agg(jsonb_build_object('name', a.alias, 'offensive', a.offensive) ORDER BY lower(a.alias), a.alias) FROM person_aliases a WHERE a.person_id = p.id), '[]'::jsonb)::text`

// AddAlias stores an alias. A case-insensitive duplicate updates the offensive
// flag and does not add a second row. An unknown person is person not found.
// dryRun writes nothing. person_aliases is the source of truth; people.aliases
// is rebuilt from it, including offensive names.
func (s *Store) AddAlias(ctx context.Context, id, alias string, offensive, dryRun bool) (Person, error) {
	if NormalizeName(alias) == "" {
		return Person{}, errors.New("empty alias")
	}
	return s.mutateAlias(ctx, id, alias, offensive, false, dryRun)
}

// RemoveAlias drops one stored alias. An unknown person is person not found.
// A missing alias is alias not found and writes nothing. dryRun writes nothing.
func (s *Store) RemoveAlias(ctx context.Context, id, alias string, dryRun bool) (Person, error) {
	return s.mutateAlias(ctx, id, alias, false, true, dryRun)
}

// mutateAlias locks the person before reading aliases, so concurrent add/remove
// operations apply to the latest alias set instead of replacing each other.
func (s *Store) mutateAlias(ctx context.Context, id, alias string, offensive, remove, dryRun bool) (Person, error) {
	parsed, err := parsePersonID(id)
	if err != nil {
		return Person{}, err
	}
	if dryRun {
		current, getErr := s.Get(ctx, id)
		if getErr != nil {
			return Person{}, getErr
		}
		if remove {
			current.Aliases, err = dropAlias(current.Aliases, alias)
		} else {
			current.Aliases = setAlias(current.Aliases, alias, offensive)
		}
		return current, err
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
	var current Person
	err = func() error {
		v, err := sqlcQueries(tx).AliasMutateAliasArgs(ctx, parsed)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&current.ID, v.ID); err != nil {
			return err
		}
		if err = sqlcAssign(&current.Name, v.Name); err != nil {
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
	current.Aliases, err = loadAliases(ctx, tx, parsed)
	if err != nil {
		return Person{}, err
	}
	next := current
	if remove {
		next.Aliases, err = dropAlias(current.Aliases, alias)
	} else {
		next.Aliases = setAlias(current.Aliases, alias, offensive)
	}
	if err != nil {
		return Person{}, err
	}
	if err := replaceAliases(ctx, tx, parsed, next.Aliases); err != nil {
		return Person{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Person{}, err
	}
	return s.Get(ctx, id)
}

func (s *Store) persistAliases(ctx context.Context, id string, aliases []Alias) error {
	parsed, err := parsePersonID(id)
	if err != nil {
		return err
	}
	pool := s.pool()
	if pool == nil {
		return ErrDatabaseUnavailable
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var found string
	err = func() error {
		v, err := sqlcQueries(tx).AliasPersistAliasesArgs(ctx, parsed)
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
	if err := replaceAliases(ctx, tx, parsed, aliases); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// replaceAliases writes person_aliases, then rebuilds people.aliases from it.
func replaceAliases(ctx context.Context, tx pgx.Tx, personID any, aliases []Alias) error {
	if err := sqlcQueries(tx).AliasReplaceAliasesArgs(ctx, personID); err != nil {
		return err
	}
	for _, alias := range dedupeAliases(aliases) {
		if err := sqlcQueries(tx).AliasReplaceAliases2Args(ctx, personID, alias.Name, alias.Offensive); err != nil {
			return err
		}
	}
	err := sqlcQueries(tx).AliasReplaceAliases3Args(ctx, personID)
	return err
}

func loadAliases(ctx context.Context, tx pgx.Tx, personID any) ([]Alias, error) {
	var raw string
	err := func() error {
		v, err := sqlcQueries(tx).AliasLoadAliasesArgs(ctx, personID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&raw, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return nil, err
	}
	return decodeAliases(raw)
}

func decodeAliases(raw string) ([]Alias, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return []Alias{}, nil
	}
	var out []Alias
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return dedupeAliases(out), nil
}

func aliasRecords(names []string) []Alias {
	names = cleanAliases(names)
	out := make([]Alias, 0, len(names))
	for _, name := range names {
		out = append(out, Alias{Name: name})
	}
	return out
}

func dedupeAliases(aliases []Alias) []Alias {
	kept := make([]Alias, 0, len(aliases))
	for _, alias := range aliases {
		name := NormalizeName(alias.Name)
		if name == "" {
			continue
		}
		found := false
		for i := range kept {
			if sameName(kept[i].Name, name) {
				found = true
				break
			}
		}
		if found {
			continue
		}
		kept = append(kept, Alias{Name: name, Offensive: alias.Offensive})
	}
	return kept
}

// setAlias adds name or updates the offensive flag of a case-insensitive match.
// The stored spelling stays. It does not append a second row.
func setAlias(have []Alias, name string, offensive bool) []Alias {
	name = NormalizeName(name)
	out := append([]Alias(nil), have...)
	if name == "" {
		if out == nil {
			return []Alias{}
		}
		return out
	}
	for i := range out {
		if sameName(out[i].Name, name) {
			out[i].Offensive = offensive
			return out
		}
	}
	return append(out, Alias{Name: name, Offensive: offensive})
}

func dropAlias(have []Alias, name string) ([]Alias, error) {
	name = NormalizeName(name)
	for i := range have {
		if name == "" || !sameName(have[i].Name, name) {
			continue
		}
		out := make([]Alias, 0, len(have)-1)
		out = append(out, have[:i]...)
		out = append(out, have[i+1:]...)
		return out, nil
	}
	return nil, ErrAliasNotFound
}

func appendAlias(have []Alias, alias string) []Alias {
	alias = NormalizeName(alias)
	if alias == "" {
		return have
	}
	for _, existing := range have {
		if sameName(existing.Name, alias) {
			return have
		}
	}
	out := append([]Alias(nil), have...)
	return append(out, Alias{Name: alias, Offensive: false})
}

func appendAliasName(have []string, alias string) []string {
	alias = NormalizeName(alias)
	if alias == "" {
		return have
	}
	for _, existing := range have {
		if sameName(existing, alias) {
			return have
		}
	}
	return append(have, alias)
}
