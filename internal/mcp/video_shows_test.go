package mcp

import (
	"context"
	"encoding/json"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestVideoShowToolsRegisteredAndOptionalMetadata(t *testing.T) {
	tools := listedToolDescriptions(t, newServer(nil))
	for _, name := range []string{"link_video_show", "unlink_video_show", "list_show_videos", "link_show_videos_by_title"} {
		if _, ok := tools[name]; !ok {
			t.Fatalf("missing %s", name)
		}
	}
	ctx := context.Background()
	srv := newServer(nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	for _, tool := range listed.Tools {
		if tool.Name != "link_video_show" {
			continue
		}
		body, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(body, &schema); err != nil {
			t.Fatal(err)
		}
	}
	if schema == nil {
		t.Fatal("link_video_show schema missing")
	}
	required := map[string]bool{}
	if values, ok := schema["required"].([]any); ok {
		for _, value := range values {
			required[value.(string)] = true
		}
	}
	for _, field := range []string{"video_id", "show_creator_id"} {
		if !required[field] {
			t.Fatalf("required fields missing %s: %v", field, schema)
		}
	}
	for _, field := range []string{"episode_number", "episode_date", "source", "confidence", "dry_run"} {
		if required[field] {
			t.Fatalf("optional field %s marked required: %v", field, schema)
		}
	}
	liveServer := newServer(nil)
	liveServer.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	liveTools := listedToolDescriptions(t, liveServer)
	if _, ok := liveTools["list_show_videos"]; !ok {
		t.Fatal("read-only list_show_videos missing from live MCP")
	}
	for _, name := range []string{"link_video_show", "unlink_video_show", "link_show_videos_by_title"} {
		if _, ok := liveTools[name]; ok {
			t.Fatalf("mutating tool %s exposed on live MCP", name)
		}
	}
}
