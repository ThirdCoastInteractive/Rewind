package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/exportq"
)

func TestExportPriorityHint(t *testing.T) {
	ctx := context.Background()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerExportQueueTools(srv, nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test-client", Version: "1"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"set_stitch_export_priority": true,
		"move_stitch_export":         true,
		"reorder_stitch_exports":     true,
		"get_stitch_export_queue":    true,
		"stitch_list_exports":        true,
	}
	seen := map[string]bool{}
	for _, tool := range listed.Tools {
		if !want[tool.Name] {
			continue
		}
		seen[tool.Name] = true
		if !strings.Contains(tool.Description, exportPriorityRenderHint) || !strings.Contains(tool.Description, "Lower number renders first") {
			t.Fatalf("%s description %q", tool.Name, tool.Description)
		}
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var schema map[string]any
		if err = json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		props, _ := schema["properties"].(map[string]any)
		pri, hasPriority := props["priority"].(map[string]any)
		if tool.Name == "set_stitch_export_priority" && !hasPriority {
			t.Fatal("set_stitch_export_priority schema has no priority param")
		}
		if !hasPriority {
			continue
		}
		desc, _ := pri["description"].(string)
		if !strings.Contains(desc, "Lower runs first") || !strings.Contains(desc, exportPriorityRenderHint) {
			t.Fatalf("%s priority schema %q", tool.Name, desc)
		}
	}
	for name := range want {
		if !seen[name] {
			t.Fatalf("missing %s", name)
		}
	}
	if !strings.Contains(findTool(t, listed.Tools, "set_stitch_export_priority").Description, "smallest number") {
		t.Fatal("named tier high was not described as the smallest number")
	}
}

func TestCensorResultSummaryOmitsSpans(t *testing.T) {
	raw := []byte(`{
		"enabled": true,
		"mode": "silence",
		"pad_ms": 150,
		"words_flagged": 4,
		"words_aligned": 2,
		"failed_words": [{"word":"nope"}],
		"status": "ok",
		"fallback": "cue",
		"words_cue_fallback": 1,
		"words_skipped": 1,
		"videos_without_transcript": ["vid-1"],
		"spans": [{"start": 1, "end": 2, "word": "damn"}]
	}`)
	view, ok := censorResultFromJSON(raw, false)
	if !ok {
		t.Fatal("expected a summary")
	}
	if len(view.Spans) != 0 {
		t.Fatalf("spans leaked into the summary: %s", view.Spans)
	}
	if view.Enabled == nil || !*view.Enabled || view.Mode != "silence" || view.Status != "ok" {
		t.Fatalf("%+v", view)
	}
	if view.PadMS == nil || *view.PadMS != 150 || view.WordsFlagged == nil || *view.WordsFlagged != 4 || view.WordsAligned == nil || *view.WordsAligned != 2 {
		t.Fatalf("counts %+v", view)
	}
	if !strings.Contains(string(view.FailedWords), "nope") {
		t.Fatalf("failed_words %s", view.FailedWords)
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"fallback", "words_cue_fallback", "words_skipped", "videos_without_transcript", "spans", "damn"} {
		if strings.Contains(string(encoded), banned) {
			t.Fatalf("encoded summary kept %s: %s", banned, encoded)
		}
	}
	detail, ok := censorResultFromJSON(raw, true)
	if !ok || !strings.Contains(string(detail.Spans), "damn") {
		t.Fatalf("detail spans %+v", detail)
	}
}

func TestCensorResultSummaryReadsNestedCounts(t *testing.T) {
	raw := []byte(`{"enabled":false,"mode":"tone","pad_ms":80,"summary":{"status":"partial"},"words":{"flagged":3,"aligned":1,"from_stored":2,"newly_aligned":1},"failed_words":["x"]}`)
	view, ok := censorResultFromJSON(raw, false)
	if !ok {
		t.Fatal("expected a summary")
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`"enabled":false`, `"mode":"tone"`, `"pad_ms":80`, `"words_flagged":3`, `"words_aligned":1`, `"failed_words":["x"]`, `"status":"partial"`} {
		if !strings.Contains(string(encoded), part) {
			t.Fatalf("missing %s in %s", part, encoded)
		}
	}
	for _, banned := range []string{"fallback", "words_cue_fallback", "words_skipped", "videos_without_transcript"} {
		if strings.Contains(string(encoded), banned) {
			t.Fatalf("encoded summary kept %s: %s", banned, encoded)
		}
	}
	if strings.Contains(string(encoded), "spans") {
		t.Fatalf("spans present: %s", encoded)
	}
	if _, ok := censorResultFromJSON([]byte(`{"spans":[{"word":"x"}]}`), false); ok {
		t.Fatal("span-only row became a list summary")
	}
	if _, ok := censorResultFromJSON(nil, false); ok {
		t.Fatal("null raw became a summary")
	}
	if _, ok := censorResultFromJSON([]byte("null"), true); ok {
		t.Fatal("json null became a summary")
	}
	if _, ok := censorResultFromJSON([]byte("{}"), false); ok {
		t.Fatal("empty object became a summary")
	}
}

func TestCensorResultUndefinedColumnOmitsField(t *testing.T) {
	if !missingCensorColumn(&pgconn.PgError{Code: "42703", Message: `column "censor_result" does not exist`}) {
		t.Fatal("42703")
	}
	if !missingCensorColumn(fmt.Errorf("select censor: %w", &pgconn.PgError{Code: "42703"})) {
		t.Fatal("wrapped 42703")
	}
	if missingCensorColumn(&pgconn.PgError{Code: "42P01"}) || missingCensorColumn(errors.New("timeout")) {
		t.Fatal("swallowed an error that is not undefined_column")
	}
	in := exportq.ListResult{Jobs: []exportq.Job{{ID: "11111111-1111-1111-1111-111111111111", Title: "kept"}}}
	out, err := stitchExportListWithCensor(context.Background(), nil, in)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := out.(exportq.ListResult)
	if !ok || len(got.Jobs) != 1 || got.Jobs[0].Title != "kept" {
		t.Fatalf("%#v", out)
	}
	status := stitchExportQueueStatus{QueueState: exportq.QueueState{ProcessingIDs: []string{"export", "frame"}, ProcessingExportIDs: []string{"export"}}}
	status.markProcessingCensorsPending()
	pending := status.CensorResult[status.ProcessingIDs[0]]
	if len(status.CensorResult) != 1 || pending.Status != "pending" || pending.Enabled != nil || pending.WordsAligned != nil {
		t.Fatalf("processing result = %#v", pending)
	}
	detail, err := stitchExportDetailWithCensor(context.Background(), nil, exportq.DetailResult{Job: exportq.Job{ID: in.Jobs[0].ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := detail.(exportq.DetailResult); !ok {
		t.Fatalf("detail type %T", detail)
	}
}

func TestCensorResultQuerySkipsDocumentSnapshot(t *testing.T) {
	if strings.Contains(stitchCensorResultSQL, "document_snapshot") || !containsAll(stitchCensorResultSQL, "censor_result", "spans", "id = ANY($1::uuid[])", "WHEN status IN ('queued', 'processing') THEN jsonb_build_object('status', 'pending')") {
		t.Fatal(stitchCensorResultSQL)
	}
}
