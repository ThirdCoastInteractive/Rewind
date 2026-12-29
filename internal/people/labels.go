package people

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// PersonNames is one person's display name and aliases, including offensive ones.
type PersonNames struct {
	Name    string
	Aliases []Alias
}

const namesByIDSQL = `
SELECT p.id::text, p.name, ` + personAliasJSON + `
FROM people p
WHERE p.id = ANY($1::uuid[])
`

type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// NamesByID loads display names and aliases for the given person ids in one query.
// Duplicate and blank ids are ignored. An unknown id is omitted.
// A nil queryer with no ids returns an empty map and does not panic.
func NamesByID(ctx context.Context, q queryer, ids []string) (map[string]PersonNames, error) {
	parsed, err := personIDArgs(ids)
	if err != nil {
		return nil, err
	}
	if len(parsed) == 0 {
		return map[string]PersonNames{}, nil
	}
	if q == nil {
		return nil, ErrDatabaseUnavailable
	}
	rows, err := q.Query(ctx, namesByIDSQL, parsed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]PersonNames)
	for rows.Next() {
		var id, name, raw string
		if err = rows.Scan(&id, &name, &raw); err != nil {
			return nil, err
		}
		aliases, err := decodeAliases(raw)
		if err != nil {
			return nil, err
		}
		key := strings.ToLower(strings.TrimSpace(id))
		if key == "" {
			continue
		}
		out[key] = PersonNames{Name: name, Aliases: aliases}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func personIDArgs(ids []string) ([]pgtype.UUID, error) {
	seen := make(map[string]struct{}, len(ids))
	out := make([]pgtype.UUID, 0, len(ids))
	for _, raw := range ids {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		id, err := parsePersonID(raw)
		if err != nil {
			return nil, err
		}
		key := strings.ToLower(id.String())
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}
