package content

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestLoadNetworkCommentersRequiresDatabase(t *testing.T) {
	_, _, err := loadNetworkCommenters(context.Background(), nil, pgtype.UUID{})
	if err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("nil database: %v", err)
	}
	_, _, err = loadNetworkCommenters(context.Background(), &db.DatabaseConnection{}, pgtype.UUID{})
	if err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("closed database: %v", err)
	}
}
