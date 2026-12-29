//go:build integration

package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

func TestStorageDeleteRejectsNonAdminToken(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,role,enabled) VALUES($1,$2,$2,'fixture','user',true)", user, user.String()); err != nil {
		t.Fatal(err)
	}
	ctx = withToken(ctx, &db.APIToken{UserID: user, Scopes: []string{"mcp:read", "mcp:write"}})
	_, _, err = deleteVideoMCP(dbc)(ctx, nil, &storageDeleteArgs{VideoID: uuid.NewString(), DryRun: true})
	if err == nil || !strings.Contains(err.Error(), "administrator access required") {
		t.Fatalf("non-admin dry run error=%v; want administrator rejection", err)
	}
}
