package creatorlink

import (
	"context"

	"thirdcoast.systems/rewind/internal/db"
)

// Apply is retained for older callers. Channel links are evidence for review
// and are never materialized into creator membership automatically.
func Apply(context.Context, *db.Queries) {}
