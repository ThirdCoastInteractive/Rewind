package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestThumbnailCatalog(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerThumbnailCatalogTools(srv, nil)
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			ctx = withToken(ctx, &db.APIToken{Scopes: []string{"mcp:read"}})
			return next(ctx, method, req)
		}
	})

	names := listedToolDescriptions(t, srv)
	for _, name := range []string{"describe_thumbnail_editor", "list_thumb_styles"} {
		if _, ok := names[name]; !ok {
			t.Fatalf("missing tool %s", name)
		}
	}
	for _, sub := range []string{"subject_big", "stack916", "list_thumb_styles", "cut_thumbnail_background", "set_thumbnail_bobblehead", "set_thumbnail_pop"} {
		if !strings.Contains(names["describe_thumbnail_editor"], sub) {
			t.Fatalf("describe description %q missing %s", names["describe_thumbnail_editor"], sub)
		}
	}
	for _, sub := range []string{"kino", "kino.jer", "lemonparty", "inherits"} {
		if !strings.Contains(names["list_thumb_styles"], sub) {
			t.Fatalf("list_thumb_styles description %q missing %s", names["list_thumb_styles"], sub)
		}
	}

	ctx := context.Background()
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	described, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "describe_thumbnail_editor", Arguments: map[string]any{}})
	if err != nil || described == nil || described.IsError || len(described.Content) == 0 {
		t.Fatalf("describe: err=%v result=%+v", err, described)
	}
	text, ok := described.Content[0].(*mcpsdk.TextContent)
	if !ok || !strings.Contains(text.Text, "subject_big") || !strings.Contains(text.Text, "stack916") {
		t.Fatalf("describe json %#v", described.Content)
	}

	listed, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "list_thumb_styles", Arguments: map[string]any{}})
	if err != nil || listed == nil || listed.IsError || len(listed.Content) == 0 {
		t.Fatalf("list builtins: err=%v result=%+v", err, listed)
	}
	styleText, ok := listed.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("list content %T", listed.Content[0])
	}
	var payload struct {
		Styles []struct {
			Key string `json:"key"`
		} `json:"styles"`
	}
	if err := json.Unmarshal([]byte(styleText.Text), &payload); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, style := range payload.Styles {
		got[style.Key] = true
	}
	for _, key := range []string{"default", "kino", "kino.jer", "lemonparty"} {
		if !got[key] {
			t.Fatalf("missing style %s in %s", key, styleText.Text)
		}
	}

	failed, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{
		Name:      "list_thumb_styles",
		Arguments: map[string]any{"project_id": "11111111-1111-1111-1111-111111111111"},
	})
	if err == nil && (failed == nil || !failed.IsError) {
		t.Fatal("nil service with project_id was accepted")
	}
}
