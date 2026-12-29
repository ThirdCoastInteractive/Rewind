//go:build integration

package content

import (
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"testing"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

func TestActivityAccessAndCursorIntegration(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err = dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	a, b := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	for _, u := range []pgtype.UUID{a, b} {
		exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", u, u.String())
	}
	sa, sb, st, tenant := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec("INSERT INTO agent_activity_sessions(id,user_id,client) VALUES($1,$2,'fixture-a'),($3,$4,'fixture-b')", sa, a, sb, b)
	exec("INSERT INTO agent_activity_sessions(id,user_id,tenant_id,client) VALUES($1,$2,$3,'tenant')", st, a, tenant)
	for _, session := range []string{sa, sb, st} {
		exec("INSERT INTO agent_activity_events(session_id,call_id,tool,status) SELECT $1,gen_random_uuid(),'fixture','completed' FROM generate_series(1,60)", session)
	}
	view := templates.ActivityView{Session: sa}
	if err = loadAgentActivity(ctx, dbc, a, false, "", &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Events) != 50 {
		t.Fatal("initial load is not bounded to 50")
	}
	oldest := view.Events[49].ID
	view.Before = oldest
	if err = loadAgentActivity(ctx, dbc, a, false, "", &view); err != nil || len(view.Events) != 10 {
		t.Fatalf("history page %d %v", len(view.Events), err)
	}
	view = templates.ActivityView{Session: sb}
	if err = loadAgentActivity(ctx, dbc, a, false, "", &view); err != nil || len(view.Events) != 0 {
		t.Fatal("cross-user events leaked", err)
	}
	if err = loadAgentActivity(ctx, dbc, a, true, "", &view); err != nil || len(view.Events) != 50 {
		t.Fatal("administrator cannot inspect workspace events", err)
	}
	cursor := view.Events[49].ID
	view.After = cursor
	view.Before = 0
	if err = loadAgentActivity(ctx, dbc, a, true, "", &view); err != nil || len(view.Events) != 49 || view.Events[0].ID <= cursor {
		t.Fatal("cursor did not resume ascending", err)
	}
	view = templates.ActivityView{Session: st}
	if err = loadAgentActivity(ctx, dbc, a, true, "", &view); err != nil || len(view.Events) != 0 {
		t.Fatal("tenant activity leaked into local workspace", err)
	}
	if err = loadAgentActivity(ctx, dbc, a, false, tenant, &view); err != nil || len(view.Events) != 50 {
		t.Fatal("own tenant events unavailable", err)
	}
}
