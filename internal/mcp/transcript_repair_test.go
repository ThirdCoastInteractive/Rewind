package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestRepairTranscriptWordsSchema(t *testing.T) {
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
	tool := findTool(t, listed.Tools, "repair_transcript_words")
	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	props, _ := schema["properties"].(map[string]any)
	for _, name := range []string{"dry_run", "video_id", "all"} {
		if _, ok := props[name]; !ok {
			t.Fatalf("schema missing %s: %s", name, raw)
		}
	}
	if !strings.Contains(tool.Description, "does not queue Whisper") {
		t.Fatalf("description %q", tool.Description)
	}
	dry, _ := props["dry_run"].(map[string]any)
	dryDesc, _ := dry["description"].(string)
	if strings.Contains(dryDesc, "Whisper") || !strings.Contains(dryDesc, "queue repair") {
		t.Fatalf("dry_run description %q", dryDesc)
	}
	read := withToken(context.Background(), &db.APIToken{
		UserID: pgtype.UUID{Bytes: uuid.MustParse("44444444-4444-4444-8444-444444444444"), Valid: true},
		Scopes: []string{"mcp:read"},
	})
	_, _, err = repairTranscriptWords(nil)(read, nil, &repairTranscriptWordsArgs{VideoID: "11111111-1111-4111-8111-111111111111"})
	if err == nil || strings.Contains(err.Error(), "mcp:write") || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("default dry_run err=%v", err)
	}
	off := false
	_, _, err = repairTranscriptWords(nil)(read, nil, &repairTranscriptWordsArgs{VideoID: "11111111-1111-4111-8111-111111111111", DryRun: &off})
	if err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("write err=%v", err)
	}
	_, _, err = repairTranscriptWords(nil)(dryRunWriteCtx(), nil, &repairTranscriptWordsArgs{VideoID: "11111111-1111-4111-8111-111111111111", DryRun: &off})
	if err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("repair must fail clearly: %v", err)
	}
	_, _, err = repairTranscriptWords(nil)(read, nil, &repairTranscriptWordsArgs{})
	if err == nil || !strings.Contains(err.Error(), "video_id or all") {
		t.Fatalf("missing selector err=%v", err)
	}
}

func TestRepairRejectsAmbiguousScopeBeforeAccess(t *testing.T) {
	_, _, err := repairTranscriptWords(nil)(dryRunWriteCtx(), nil, &repairTranscriptWordsArgs{VideoID: "11111111-1111-4111-8111-111111111111", All: true})
	if err == nil || !strings.Contains(err.Error(), "either") {
		t.Fatalf("mixed scope = %v", err)
	}
}
