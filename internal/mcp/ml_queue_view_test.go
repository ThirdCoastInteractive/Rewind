package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestQueuedKindViewRequiresJobList(t *testing.T) {
	_, err := queuedKindView(context.Background(), nil, pgtype.UUID{}, "diarize")
	if err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("nil queries: %v", err)
	}
}
