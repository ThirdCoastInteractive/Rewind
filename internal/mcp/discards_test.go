package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestUndiscardRefusesAuthenticatedBotBeforeDatabaseAccess(t *testing.T) {
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	ctx := withToken(context.Background(), &db.APIToken{UserID: owner, Scopes: []string{"mcp:write"}})
	_, _, err := undiscardMCP(nil)(ctx, nil, &restoreDiscardArgs{ID: uuid.NewString()})
	if err == nil || !strings.Contains(err.Error(), "trusted human identity") {
		t.Fatalf("undiscard error=%v, want trusted-human refusal", err)
	}
}
