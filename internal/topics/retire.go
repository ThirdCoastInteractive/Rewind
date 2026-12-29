package topics

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wiki"
)

func sqlcQueries(q any) *db.Queries { return db.Adapt(q) }

func sqlcAssign(dest any, src any) error { return db.Assign(dest, src) }

const underThresholdReason = "under_threshold"

// handWrittenActorKinds are updated_by / actor kinds a person wrote.
// System, empty, and resolver values are not in this list, so those stubs can be retired.
func handWrittenActorKinds() []string {
	return []string{"user", "human", "agent", "person"}
}

func handWrittenKindList() string {
	kinds := handWrittenActorKinds()
	parts := make([]string, len(kinds))
	for i, kind := range kinds {
		parts[i] = "'" + kind + "'"
	}
	return strings.Join(parts, ", ")
}

// retireUnderThresholdSQL archives topic stubs only. $1 is the tenant,
// $2 the moment threshold, $3 the channel threshold. Defaults are 8 and 2.
func retireUnderThresholdSQL() string {
	kinds := handWrittenKindList()
	return `
WITH retired AS (
    UPDATE wiki_pages AS p
    SET status = 'archived'
    WHERE p.tenant_id = $1
      AND p.tree = 'topic'
      AND p.status = 'stub'
      AND lower(btrim(split_part(btrim(coalesce(p.updated_by, '')), ':', 1))) NOT IN (` + kinds + `)
      AND NOT EXISTS (
          SELECT 1
          FROM wiki_revisions r
          WHERE r.tenant_id = p.tenant_id
            AND r.tree = p.tree
            AND r.slug = p.slug
            AND lower(btrim(r.actor_kind)) IN (` + kinds + `)
      )
      AND NOT EXISTS (
          SELECT 1
          FROM topics t
          WHERE t.tenant_id = p.tenant_id
            AND t.slug = p.slug
            AND lower(btrim(t.origin)) IN (` + kinds + `)
      )
      AND (
          NOT EXISTS (
              SELECT 1
              FROM topic_tags g
              WHERE g.tenant_id = p.tenant_id
                AND g.slug = p.slug
          )
          OR EXISTS (
              SELECT 1
              FROM topic_tags g
              WHERE g.tenant_id = p.tenant_id
                AND g.slug = p.slug
                AND (g.moment_count < $2 OR g.channel_count < $3)
          )
      )
    RETURNING p.slug
)
SELECT slug FROM retired`
}

// RetireUnderThreshold archives topic stubs a person did not write when the
// tag is missing or under the promotion threshold. A second call archives 0.
// Creator, channel, and clipping pages are left alone. Rows, revisions, and
// moments are not deleted. Tombstones use reason under_threshold.
func (s *Store) RetireUnderThreshold(ctx context.Context) (int, error) {
	if _, ok := scopedTenant(ctx); !ok {
		return 0, fmt.Errorf("topic tenant is required")
	}
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("topic store is required")
	}
	tenant := wiki.TenantFromContext(ctx)
	th := s.thresholdOrDefault()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)

	slugs, err := retiredSlugs(ctx, tx, tenant, th)
	if err != nil {
		return 0, err
	}
	if err := tombstoneRetired(ctx, tx, tenant, slugs); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(slugs), nil
}

func retiredSlugs(ctx context.Context, tx pgx.Tx, tenant pgtype.UUID, th Threshold) ([]string, error) {
	rows, err := tx.Query(ctx, retireUnderThresholdSQL(), tenant, th.Moments, th.Channels)
	if err != nil {
		return nil, fmt.Errorf("retire under-threshold topics: %w", err)
	}
	defer rows.Close()
	var slugs []string
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, err
		}
		if slug != "" {
			slugs = append(slugs, slug)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return slugs, nil
}

// tombstoneRetired records the slug and its aliases. Same shape as writeTombstone.
func tombstoneRetired(ctx context.Context, tx pgx.Tx, tenant pgtype.UUID, slugs []string) error {
	if len(slugs) == 0 {
		return nil
	}
	if err := sqlcQueries(tx).TombstoneRetiredSlugsArgs(ctx, tenant, slugs, underThresholdReason); err != nil {
		return fmt.Errorf("tombstone retired topics: %w", err)
	}
	if err := sqlcQueries(tx).TombstoneRetiredAliasesArgs(ctx, tenant, slugs, underThresholdReason); err != nil {
		return fmt.Errorf("tombstone retired aliases: %w", err)
	}
	return nil
}
