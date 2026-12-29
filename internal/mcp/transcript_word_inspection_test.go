package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestInspectTranscriptWordTimingsToolSchema(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerExportCensorTools(srv, nil)
	ctx := context.Background()
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tool := findTool(t, listed.Tools, "inspect_transcript_word_timings")
	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	props, _ := schema["properties"].(map[string]any)
	if _, ok := props["video_id"]; !ok {
		t.Fatalf("missing video_id: %s", raw)
	}
	for _, candidate := range listed.Tools {
		if candidate.Name == "align_censor_words" {
			t.Fatal("obsolete alignment tool remains registered")
		}
	}
	if !strings.Contains(tool.Description, "stored cues") {
		t.Fatalf("description %q", tool.Description)
	}
	read := withToken(ctx, &db.APIToken{})
	_, _, err = inspectTranscriptWordTimings(nil)(read, nil, &inspectTranscriptWordTimingsArgs{})
	if err == nil || !strings.Contains(err.Error(), "video_id is required") {
		t.Fatalf("missing id error=%v", err)
	}
}
