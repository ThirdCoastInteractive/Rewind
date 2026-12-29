package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestThumbnailExamples(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerThumbnailExampleTools(srv)
	registerThumbnailCatalogTools(srv, nil)
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			ctx = withToken(ctx, &db.APIToken{Scopes: []string{"mcp:read"}})
			return next(ctx, method, req)
		}
	})

	names := listedToolDescriptions(t, srv)
	desc, ok := names["list_thumbnail_examples"]
	if !ok {
		t.Fatal("missing tool list_thumbnail_examples")
	}
	for _, sub := range []string{"subject_big", "stack916", "set_thumbnail_grade", "set_youtube_thumbnail"} {
		if !strings.Contains(desc, sub) {
			t.Fatalf("list_thumbnail_examples description %q missing %s", desc, sub)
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

	listed, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "list_thumbnail_examples", Arguments: map[string]any{}})
	if err != nil || listed == nil || listed.IsError || len(listed.Content) == 0 {
		t.Fatalf("list examples: err=%v result=%+v", err, listed)
	}
	text, ok := listed.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("list content %T", listed.Content[0])
	}
	var payload struct {
		Examples []struct {
			Name  string `json:"name"`
			Does  string `json:"does"`
			Calls []struct {
				Tool      string         `json:"tool"`
				Arguments map[string]any `json:"arguments"`
			} `json:"calls"`
		} `json:"examples"`
	}
	if err := json.Unmarshal([]byte(text.Text), &payload); err != nil {
		t.Fatal(err)
	}
	want := []string{"subject_big_host_pip", "short_stack", "face_bobble", "sticker_pop", "graded_border", "vignette_tilt_shadow", "clipart_sticker", "publish_cover"}
	if len(payload.Examples) != len(want) {
		t.Fatalf("got %d examples, want %d", len(payload.Examples), len(want))
	}
	byName := map[string]int{}
	for i, example := range payload.Examples {
		if example.Name != want[i] {
			t.Fatalf("example %d = %s, want %s", i, example.Name, want[i])
		}
		byName[example.Name] = i
	}
	subject := payload.Examples[byName["subject_big_host_pip"]]
	foundLayout := false
	for _, call := range subject.Calls {
		if layout, _ := call.Arguments["layout"].(string); layout == "subject_big" {
			foundLayout = true
		}
	}
	if !foundLayout {
		t.Fatalf("subject_big arguments missing layout subject_big: %+v", subject.Calls)
	}
	publish := payload.Examples[byName["publish_cover"]]
	foundYouTube := false
	for _, call := range publish.Calls {
		if call.Tool == "set_youtube_thumbnail" {
			foundYouTube = true
		}
	}
	if !foundYouTube {
		t.Fatalf("publish example missing set_youtube_thumbnail: %+v", publish.Calls)
	}
	bobble := payload.Examples[byName["face_bobble"]]
	for _, call := range bobble.Calls {
		if call.Tool != "set_thumbnail_bobblehead" {
			continue
		}
		if _, ok := call.Arguments["head_scale"]; ok {
			t.Fatalf("bobblehead arguments include head_scale: %+v", call.Arguments)
		}
	}
	border := payload.Examples[byName["graded_border"]]
	for _, call := range border.Calls {
		if call.Tool != "set_thumbnail_border" {
			continue
		}
		if _, ok := call.Arguments["width"]; ok {
			t.Fatalf("border arguments include width: %+v", call.Arguments)
		}
	}

	described, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "describe_thumbnail_editor", Arguments: map[string]any{}})
	if err != nil || described == nil || described.IsError || len(described.Content) == 0 {
		t.Fatalf("describe: err=%v result=%+v", err, described)
	}
	body, ok := described.Content[0].(*mcpsdk.TextContent)
	if !ok || !strings.Contains(body.Text, "set_thumbnail_grade") || !strings.Contains(body.Text, "list_thumbnail_examples") {
		t.Fatalf("describe json %#v", described.Content)
	}
}
