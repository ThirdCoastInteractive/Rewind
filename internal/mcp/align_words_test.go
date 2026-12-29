package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAlignTranscriptWordsDoesNotNeedACaption(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerAlignTranscriptTools(srv, nil)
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
	tool := findTool(t, listed.Tools, "align_transcript_words")
	if strings.Contains(tool.Description, "caption_id") || !strings.Contains(tool.Description, "does not queue Whisper") {
		t.Fatalf("description %q", tool.Description)
	}

	write := dryRunWriteCtx()
	read := withToken(context.Background(), &db.APIToken{
		UserID: pgtype.UUID{Bytes: uuid.MustParse("44444444-4444-4444-8444-444444444444"), Valid: true},
		Scopes: []string{"mcp:read"},
	})
	video := "11111111-1111-4111-8111-111111111111"
	fn := alignTranscriptWords(nil)
	res, _, err := fn(write, nil, &alignTranscriptWordsArgs{VideoID: video})
	if err != nil {
		t.Fatal(err)
	}
	body := toolObject(t, res)
	jobs, _ := body["jobs"].([]any)
	if body["dry_run"] != true || len(jobs) != 1 {
		t.Fatalf("%#v", body)
	}
	row, _ := jobs[0].(map[string]any)
	if row["status"] != "range_only" || row["job_id"] != nil {
		t.Fatalf("dry run must not claim an alignment job: %#v", row)
	}
	off := false
	if _, _, err = fn(read, nil, &alignTranscriptWordsArgs{VideoID: video, DryRun: &off}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("write err=%v", err)
	}
	start, end := 1.0, 1.0
	if _, _, err = fn(write, nil, &alignTranscriptWordsArgs{VideoID: video, Start: &start, End: &end}); err == nil || !strings.Contains(err.Error(), "end must be greater than start") {
		t.Fatalf("range err=%v", err)
	}
	if _, _, err = fn(write, nil, &alignTranscriptWordsArgs{VideoID: video, DryRun: &off}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("repair must fail clearly: %v", err)
	}
	if _, _, err = fn(write, nil, &alignTranscriptWordsArgs{ProjectID: video, DryRun: &off}); err == nil || !strings.Contains(err.Error(), "database unavailable") {
		t.Fatalf("project err=%v", err)
	}
	if _, _, err = fn(context.Background(), nil, &alignTranscriptWordsArgs{VideoID: video}); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("auth err=%v", err)
	}
}
