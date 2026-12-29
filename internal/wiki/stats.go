package wiki

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// RefreshTopicStats rewrites the wiki_list coverage columns for topic slugs
// from current context-window binds. A slug with no remaining windows is
// zeroed and sample_titles and top_channel are cleared. Status is unchanged,
// so an archived page stays archived. tx must be the caller's transaction.
func (s *Store) RefreshTopicStats(ctx context.Context, tx pgx.Tx, tenant pgtype.UUID, slugs []string) error {
	slugs = refreshSlugs(slugs)
	if len(slugs) == 0 {
		return nil
	}
	if tx == nil {
		return fmt.Errorf("topic stats refresh requires a transaction")
	}
	err := sqlcQueries(tx).RefreshTopicStatsArgs(ctx, tenant, slugs)
	return err
}

func refreshSlugs(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, slug := range in {
		slug = Slug(slug)
		if slug == "" {
			continue
		}
		if _, ok := seen[slug]; ok {
			continue
		}
		seen[slug] = struct{}{}
		out = append(out, slug)
	}
	return out
}
