package mcp

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/creative"
	"thirdcoast.systems/rewind/internal/db"
)

func TestProductionMCP(t *testing.T) {
	ctx := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:read"}})
	a, b := sdk.NewInMemoryTransports()
	srv := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	registerCreative(srv, nil)
	ss, e := srv.Connect(ctx, a, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer ss.Close()
	cl, e := sdk.NewClient(&sdk.Implementation{Name: "fixture", Version: "1"}, nil).Connect(ctx, b, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer cl.Close()
	for name, args := range map[string]any{"creative_apply": map[string]any{"change": map[string]any{"name": "Test", "operation_key": "create", "expected_revision": 0, "put": []any{map[string]any{"id": "asset", "name": "Asset", "kind": "media", "status": "draft", "data": map[string]any{"fields": []string{"a"}}}}}}, "creative_run": map[string]any{"project_id": "test", "action": "visual_dispatch", "params": map[string]any{"id": "take", "expected_revision": 42}}} {
		r, e := cl.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if e != nil || !r.IsError {
			t.Fatalf("%s: %v %v", name, r, e)
		}
	}
	for _, mime := range []string{"audio/mpeg", "image/jpeg", "video/mp4"} {
		r, _, e := productionResult(creative.Result{MIME: mime, Media: []byte("payload")})
		if e != nil || len(r.Content) != 2 {
			t.Fatal(e)
		}
		if mime == "audio/mpeg" {
			if _, ok := r.Content[1].(*sdk.AudioContent); !ok {
				t.Fatal("audio not playable")
			}
		}
	}
}
