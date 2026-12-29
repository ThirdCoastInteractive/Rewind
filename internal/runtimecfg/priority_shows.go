package runtimecfg

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

// PriorityCreatorIDs parses ml.priority_shows into creator UUIDs.
// Blank and invalid entries are skipped. The result is never nil.
func PriorityCreatorIDs(ctx context.Context) []pgtype.UUID {
	out := make([]pgtype.UUID, 0)
	for _, part := range strings.Split(String(ctx, "ml.priority_shows"), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		var id pgtype.UUID
		if err := id.Scan(part); err != nil || !id.Valid {
			continue
		}
		out = append(out, id)
	}
	return out
}
