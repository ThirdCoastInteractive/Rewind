//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchEditorMCPWireParity(t *testing.T) {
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
	u := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	p := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", u, u.String(), u.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'Untitled','[]','[]')", p, u); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM users WHERE id=$1", u)
	tok := &db.APIToken{UserID: u, Scopes: []string{"mcp:read", "mcp:write"}}
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(c context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			return next(withToken(c, tok), method, req)
		}
	})
	registerStitchEditorTools(srv, dbc)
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
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		r, e := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
		if e != nil {
			t.Fatal(e)
		}
		if r.IsError {
			if tc, ok := r.Content[0].(*mcpsdk.TextContent); ok {
				t.Fatalf("%s error: %s", name, tc.Text)
			}
			t.Fatalf("%s error", name)
		}
		var out map[string]any
		if e = json.Unmarshal([]byte(r.Content[0].(*mcpsdk.TextContent).Text), &out); e != nil {
			t.Fatal(e)
		}
		return out
	}
	// A preview of a legacy project must not implicitly Enable (migrate) it.
	legacy, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "stitch_apply", Arguments: map[string]any{"project_id": p.String(), "expected_revision": float64(0), "operation_key": "preview-legacy", "summary": "preview", "dry_run": true, "operations": []any{map[string]any{"type": "set_title", "title": "preview"}}}})
	if err != nil || !legacy.IsError {
		t.Fatalf("legacy dry-run should report unavailable canonical snapshot: %v %v", legacy, err)
	}
	var enabled bool
	if err = pool.QueryRow(ctx, "SELECT editor_enabled FROM stitch_projects WHERE id=$1", p).Scan(&enabled); err != nil || enabled {
		t.Fatalf("legacy dry-run enabled the project: enabled=%v err=%v", enabled, err)
	}
	inspect := call("stitch_inspect", map[string]any{"project_id": p.String()})
	if inspect["revision"] != float64(0) {
		t.Fatalf("inspect=%v", inspect)
	}
	if _, ok := inspect["resolved"]; !ok {
		t.Fatal("missing resolved")
	}
	preview := call("stitch_apply", map[string]any{"project_id": p.String(), "expected_revision": float64(0), "operation_key": "preview-title", "summary": "preview", "dry_run": true, "operations": []any{map[string]any{"type": "set_title", "title": "preview only"}}})
	if preview["dry_run"] != true || preview["revision"] != float64(0) || preview["would_revision"] != float64(1) || preview["edit_id"] != nil || preview["changed_ids"] == nil || preview["diff"] == nil {
		t.Fatalf("unexpected dry-run response: %v", preview)
	}
	var historyCount int
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM stitch_edits WHERE project_id=$1", p).Scan(&historyCount); err != nil || historyCount != 0 {
		t.Fatalf("dry-run wrote edit history: count=%d err=%v", historyCount, err)
	}
	var storedRevision int64
	if err = pool.QueryRow(ctx, "SELECT revision FROM stitch_projects WHERE id=$1", p).Scan(&storedRevision); err != nil || storedRevision != 0 {
		t.Fatalf("dry-run changed revision: revision=%d err=%v", storedRevision, err)
	}
	large := stitch.Document{Version: 1, FPS: 30, Width: 1080, Height: 1920, Segments: []stitch.Segment{{ID: "a", Type: "clip", StartUS: 0, DurationUS: 10_000_000}}}
	for i := 0; i < 500; i++ {
		large.Captions = append(large.Captions, stitch.Caption{ID: fmt.Sprintf("cap-%03d", i), SegmentID: "a", Text: strings.Repeat("word ", 5), StartUS: 1_000_000, EndUS: 5_000_000, Alignment: "unaligned"})
	}
	largeRaw, err := json.Marshal(large)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE stitch_projects SET document=$2 WHERE id=$1", p, largeRaw); err != nil {
		t.Fatal(err)
	}
	largePreview := call("stitch_apply", map[string]any{"project_id": p.String(), "expected_revision": float64(0), "operation_key": "preview-many-captions", "summary": "preview captions", "dry_run": true, "operations": []any{map[string]any{"type": "teaser_caption", "teaser_caption": map[string]any{"max_chars_per_line": 16, "max_lines": 1}}}})
	largeDoc, _ := largePreview["document"].(map[string]any)
	largeCaptions, _ := largeDoc["captions"].([]any)
	if len(largeCaptions) <= 500 || largePreview["revision"] != float64(0) || largePreview["would_revision"] != float64(1) {
		t.Fatalf("500-caption alias expansion did not preview correctly: count=%d result=%v", len(largeCaptions), largePreview)
	}
	_ = call("stitch_apply", map[string]any{"project_id": p.String(), "expected_revision": float64(0), "operation_key": "preview-alignment", "summary": "preview alignment", "dry_run": true, "operations": []any{map[string]any{"type": "request_alignment", "target_id": "cap-000", "language": "en"}}})
	var alignmentJobs int
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM stitch_alignment_jobs WHERE project_id=$1", p).Scan(&alignmentJobs); err != nil || alignmentJobs != 0 {
		t.Fatalf("dry-run created alignment jobs: count=%d err=%v", alignmentJobs, err)
	}
	apply := call("stitch_apply", map[string]any{"project_id": p.String(), "expected_revision": float64(0), "operation_key": "mcp-title", "summary": "title", "operations": []any{map[string]any{"type": "set_title", "title": "MCP"}}})
	if apply["revision"] != float64(1) {
		t.Fatalf("apply=%v", apply)
	}
	if apply["summary"] != "title" || apply["edit_id"] == nil || apply["changed_ids"] == nil {
		t.Fatalf("missing command attribution/result: %v", apply)
	}
	retry := call("stitch_apply", map[string]any{"project_id": p.String(), "expected_revision": float64(0), "operation_key": "mcp-title", "summary": "title", "operations": []any{map[string]any{"type": "set_title", "title": "MCP"}}})
	if retry["edit_id"] != apply["edit_id"] || retry["revision"] != apply["revision"] {
		t.Fatalf("retry changed committed edit: %v", retry)
	}
	stale := cs
	_ = stale
	r, e := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "stitch_apply", Arguments: map[string]any{"project_id": p.String(), "expected_revision": float64(0), "operation_key": "mcp-stale", "summary": "stale", "operations": []any{map[string]any{"type": "set_title", "title": "bad"}}}})
	if e != nil || !r.IsError {
		t.Fatalf("stale accepted: %v %v", r, e)
	}
	encodedConflict, _ := json.Marshal(r.StructuredContent)
	var conflict map[string]any
	_ = json.Unmarshal(encodedConflict, &conflict)
	if conflict["current_revision"] != float64(1) {
		t.Fatalf("missing conflict revision: %s", encodedConflict)
	}
	state := call("stitch_inspect", map[string]any{"project_id": p.String()})
	if state["revision"] != float64(1) {
		t.Fatalf("state=%v", state)
	}
	canonical, err := stitch.NewStore(dbc).Get(ctx, u, p)
	if err != nil || canonical.Document.Title != "MCP" {
		t.Fatalf("MCP/store state mismatch: %+v %v", canonical, err)
	}
	undone := call("stitch_undo", map[string]any{"project_id": p.String(), "expected_revision": 1, "operation_key": "mcp-undo", "summary": "Undo title"})
	if undone["revision"] != float64(2) || undone["summary"] != "Undo title" {
		t.Fatalf("undo response: %v", undone)
	}
	fx := map[string]any{"type": "upsert_effect", "target_id": "beat-punch", "kind": "punch_in", "start_us": 1000000, "length_frames": 6}
	applied := call("stitch_apply", map[string]any{"project_id": p.String(), "expected_revision": 2, "operation_key": "mcp-effects", "summary": "Punch in for six frames", "operations": []any{fx}})
	if applied["revision"] != float64(3) {
		t.Fatal("effect commit failed")
	}
	for _, check := range []struct{ start, end, want int }{{1100000, 1300000, 1}, {1200000, 1400000, 0}} {
		view := call("stitch_inspect", map[string]any{"project_id": p.String(), "start_us": check.start, "end_us": check.end})
		effects, ok := view["effects"].([]any)
		if !ok || len(effects) != check.want {
			t.Fatalf("effect range %v returned %v", check, effects)
		}
	}
	tok.UserID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
	foreign, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "stitch_inspect", Arguments: map[string]any{"project_id": p.String()}})
	if err == nil && !foreign.IsError {
		t.Fatal("foreign project inspect accepted")
	}
}

var _ = stitch.Document{}
