package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestStorageToolsRegisteredWithConfirmationSchema(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "fixture", Version: "1"}, nil)
	registerStorageTools(srv, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "fixture", Version: "1"}, nil)
	cs, err := client.Connect(context.Background(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"delete_video", "delete_channel", "protect_video", "protect_channel", "list_storage"} {
		findTool(t, listed.Tools, name)
	}
	for _, gone := range []string{"restore_video", "restore_channel"} {
		for _, tool := range listed.Tools {
			if tool.Name == gone {
				t.Fatalf("retired tool still registered: %s", gone)
			}
		}
	}
	for _, name := range []string{"delete_video", "delete_channel"} {
		tool := findTool(t, listed.Tools, name)
		if !strings.Contains(tool.Description, "dry_run") || !strings.Contains(tool.Description, "mcp:write") || !strings.Contains(tool.Description, "confirm_token") {
			t.Fatalf("%s description omits safeguards: %s", name, tool.Description)
		}
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var schema map[string]any
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		properties, ok := schema["properties"].(map[string]any)
		if !ok || properties["dry_run"] == nil || properties["confirm_token"] == nil || properties["delete_generated"] == nil || properties["delete_metadata"] == nil {
			t.Fatalf("%s confirmation schema is incomplete: %#v", name, schema)
		}
	}
}

func TestStorageDeleteRequiresWriteAndConfirmation(t *testing.T) {
	read := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	if _, _, err := deleteVideoMCP(nil)(read, nil, &storageDeleteArgs{VideoID: "11111111-1111-1111-1111-111111111111", DryRun: true}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("read-only dry run error=%v", err)
	}
	write := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:write"}})
	if _, _, err := deleteVideoMCP(nil)(write, nil, &storageDeleteArgs{VideoID: "11111111-1111-1111-1111-111111111111"}); err == nil || !strings.Contains(err.Error(), "confirm_token must be delete") {
		t.Fatalf("unconfirmed delete error=%v", err)
	}
	if _, _, err := deleteVideoMCP(nil)(write, nil, &storageDeleteArgs{VideoID: "11111111-1111-1111-1111-111111111111", DryRun: true}); err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatalf("dry run should bypass confirmation and reach admin/database validation, got %v", err)
	}
}
