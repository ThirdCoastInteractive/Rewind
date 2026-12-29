//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAgentStatusIntegration(t *testing.T) {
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
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$2,'fixture',true)", user, user.String()); err != nil {
		t.Fatal(err)
	}
	cs, err := LocalSession(ctx, dbc, user)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		r, e := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
		if e != nil || r.IsError {
			t.Fatalf("%s: %v %+v", name, e, r)
		}
		var out map[string]any
		if e = json.Unmarshal([]byte(r.Content[0].(*mcpsdk.TextContent).Text), &out); e != nil {
			t.Fatal(e)
		}
		return out
	}
	first := call("set_agent_status", map[string]any{"name": "KC editor", "description": "Clip complete beats", "current_task": "Reviewing reactions", "state": "working"})
	sid := first["session_id"].(string)
	call("whoami", map[string]any{})
	call("set_agent_status", map[string]any{"name": "KC exporter", "current_task": "", "state": "waiting"})
	var name, description, task, state string
	if err = pool.QueryRow(ctx, "SELECT profile->>'name',profile->>'description',profile->>'current_task',profile->>'state' FROM agent_activity_sessions WHERE id=$1", sid).Scan(&name, &description, &task, &state); err != nil {
		t.Fatal(err)
	}
	if name != "KC exporter" || description != "Clip complete beats" || task != "" || state != "waiting" {
		t.Fatalf("partial update lost fields: %s %s %s %s", name, description, task, state)
	}
	if err = pool.QueryRow(ctx, "SELECT profile->>'name',profile->>'current_task' FROM agent_activity_events WHERE session_id=$1 AND tool='whoami' AND status='completed' ORDER BY id DESC LIMIT 1", sid).Scan(&name, &task); err != nil {
		t.Fatal(err)
	}
	if name != "KC editor" || task != "Reviewing reactions" {
		t.Fatalf("history changed after rename: %s %s", name, task)
	}
	other := withSession(withToken(ctx, &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:write"}}), sessionInfo{ID: sid})
	value := "spoofed"
	if _, _, err = setAgentStatus(dbc)(other, nil, &agentStatusArgs{Name: &value}); err == nil {
		t.Fatal("another user changed session profile")
	}
	readonly := withSession(withToken(ctx, &db.APIToken{UserID: user, Scopes: []string{"mcp:read"}}), sessionInfo{ID: sid})
	if _, _, err = setAgentStatus(dbc)(readonly, nil, &agentStatusArgs{Name: &value}); err == nil {
		t.Fatal("read-only token changed session profile")
	}
}
