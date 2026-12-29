package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/exportq"
)

func TestGetStitchExportQueueUsesListingQueryNotSnapshot(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	src, err := os.ReadFile(filepath.Join(filepath.Dir(file), "export_queue_service.go"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	start := strings.Index(text, `"get_stitch_export_queue"`)
	end := strings.Index(text, `"get_stitch_export"`)
	if start < 0 || end < start {
		t.Fatal("get_stitch_export_queue handler missing")
	}
	body := text[start:end]
	if !strings.Contains(body, "service.Queue(") {
		t.Fatal("queue tool does not call the listing-backed queue read")
	}
	for _, banned := range []string{"Snapshot(", "snapshotSQL", "document_snapshot", "stitch_export_is_short", "jsonb_array_elements"} {
		if strings.Contains(body, banned) {
			t.Fatalf("queue tool scans the snapshot builder via %s", banned)
		}
	}
	queueSrc, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "exportq", "service.go"))
	if err != nil {
		t.Fatal(err)
	}
	qtext := string(queueSrc)
	qstart := strings.Index(qtext, "func (s *Service) Queue(")
	qend := strings.Index(qtext, "func (s *Service) Detail(")
	if qstart < 0 || qend < qstart {
		t.Fatal("Queue missing")
	}
	qbody := qtext[qstart:qend]
	if !strings.Contains(qbody, "s.listingQuery(") {
		t.Fatal("Queue does not use the listing query")
	}
	if strings.Contains(qbody, "Snapshot(") || strings.Contains(qbody, "document_snapshot") || strings.Contains(qbody, ".authorize") {
		t.Fatal("Queue still scans the snapshot builder")
	}
}

func TestExportCancelDryRunCount(t *testing.T) {
	if strings.Contains(strings.ToLower(exportCancelUpdateSQL), "delete") || strings.Contains(exportCancelUpdateSQL, "videos") || strings.Contains(exportCancelUpdateSQL, "file_path") {
		t.Fatal(exportCancelUpdateSQL)
	}
	if !strings.Contains(exportCancelUpdateSQL, "status = 'cancelled'") || !strings.Contains(exportCancelUpdateSQL, "status = 'queued'") || !strings.Contains(exportCancelUpdateSQL, "status <> 'cancelled'") {
		t.Fatal(exportCancelUpdateSQL)
	}
	if strings.Contains(exportCancelUpdateSQL, "status = 'queued'") && strings.Contains(exportCancelUpdateSQL, "SET status = 'queued'") {
		t.Fatal("cancel requeues")
	}

	now := time.Date(2026, 10, 14, 15, 0, 0, 0, time.UTC)
	jobs := []exportCancelJob{
		{ID: "p1a", Status: "queued", ProjectID: "p1", FolderID: "f1", Width: 1080, Height: 1920, Created: now.Add(-2 * time.Hour)},
		{ID: "p1b", Status: "queued", ProjectID: "p1", FolderID: "f1", Width: 1920, Height: 1080, Created: now.Add(-30 * time.Minute)},
		{ID: "p2", Status: "queued", ProjectID: "p2", FolderID: "f2", Width: 1080, Height: 1920, Created: now.Add(-3 * time.Hour)},
		{ID: "run", Status: "processing", ProjectID: "p1", FolderID: "f1", Width: 1080, Height: 1920, Created: now.Add(-4 * time.Hour)},
		{ID: "done", Status: "ready", ProjectID: "p1", FolderID: "f1", Created: now.Add(-5 * time.Hour)},
		{ID: "stop", Status: "cancelled", ProjectID: "p1", FolderID: "f1", Created: now.Add(-6 * time.Hour)},
		{ID: "frame", Status: "queued", ProjectID: "p1", FolderID: "f1", Kind: "frame", Created: now.Add(-2 * time.Hour)},
		{ID: "oldland", Status: "queued", ProjectID: "p3", FolderID: "f3", Width: 1920, Height: 1080, Created: now.Add(-48 * time.Hour)},
		{ID: "nine", Status: "queued", ProjectID: "p4", FolderID: "f4", Aspect: "9:16", Created: now.Add(-time.Hour)},
	}
	project := exportCancelFilter{ProjectID: "p1"}
	n, writes, next := applyExportCancel(jobs, project, true)
	if n != 2 || writes != 0 || queuedExportMatches(next, project) != 2 {
		t.Fatalf("dry run count=%d writes=%d left=%d", n, writes, queuedExportMatches(next, project))
	}
	if statusOf(next, "stop") != "cancelled" || statusOf(next, "run") != "processing" || statusOf(next, "frame") != "queued" {
		t.Fatal("dry run changed rows")
	}
	n, writes, next = applyExportCancel(jobs, project, false)
	if n != 2 || writes != 2 || queuedExportMatches(next, project) != 0 {
		t.Fatalf("real run count=%d writes=%d left=%d", n, writes, queuedExportMatches(next, project))
	}
	if statusOf(next, "p1a") != "cancelled" || statusOf(next, "p1b") != "cancelled" || statusOf(next, "p2") != "queued" || statusOf(next, "stop") != "cancelled" || statusOf(next, "done") != "ready" || statusOf(next, "frame") != "queued" {
		t.Fatalf("%+v", next)
	}
	if n, _, _ := applyExportCancel(jobs, exportCancelFilter{FolderID: "f2"}, true); n != 1 {
		t.Fatalf("folder %d", n)
	}
	if n, _, _ := applyExportCancel(jobs, exportCancelFilter{Orientation: "portrait"}, true); n != 3 {
		t.Fatalf("portrait %d", n)
	}
	if n, _, _ := applyExportCancel(jobs, exportCancelFilter{Orientation: "9:16"}, true); n != 3 {
		t.Fatalf("9:16 %d", n)
	}
	if n, _, _ := applyExportCancel(jobs, exportCancelFilter{Orientation: "landscape"}, true); n != 2 {
		t.Fatalf("landscape %d", n)
	}
	if n, _, _ := applyExportCancel(jobs, exportCancelFilter{Before: now.Add(-time.Hour)}, true); n != 3 {
		t.Fatalf("age %d", n)
	}
	if n, writes, next := applyExportCancel(jobs, exportCancelFilter{All: true}, true); n != 5 || writes != 0 || queuedExportMatches(next, exportCancelFilter{All: true}) != 5 {
		t.Fatalf("all dry count=%d writes=%d", n, writes)
	}

	counts, cancelWrites := 0, 0
	ops := exportCancelOps{
		Count: func(context.Context, exportCancelFilter) (int, error) {
			counts++
			return 4, nil
		},
		Cancel: func(context.Context, exportCancelFilter) (int, error) {
			cancelWrites++
			return 0, nil
		},
	}
	if _, _, err := runCancelStitchExports(context.Background(), &cancelStitchExportsArgs{All: true, DryRun: true}, ops); err == nil || !strings.Contains(err.Error(), "mcp:write") || counts != 0 || cancelWrites != 0 {
		t.Fatalf("unauthenticated dry run: %v counts=%d writes=%d", err, counts, cancelWrites)
	}
	ctx := withToken(context.Background(), &db.APIToken{Name: "fixture", Scopes: []string{"mcp:write"}})
	res, _, err := runCancelStitchExports(ctx, &cancelStitchExportsArgs{All: true, DryRun: true}, ops)
	if err != nil || counts != 1 || cancelWrites != 0 {
		t.Fatalf("dry run err=%v counts=%d writes=%d", err, counts, cancelWrites)
	}
	got := toolObject(t, res)
	if got["dry_run"] != true || got["count"] != float64(4) || got["status"] != "would_cancel" {
		t.Fatalf("%v", got)
	}
	res, _, err = runCancelStitchExports(ctx, &cancelStitchExportsArgs{All: true, ConfirmToken: "delete"}, ops)
	if err != nil || counts != 2 || cancelWrites != 1 {
		t.Fatalf("real err=%v counts=%d writes=%d", err, counts, cancelWrites)
	}
	got = toolObject(t, res)
	if got["dry_run"] != false || got["count"] != float64(4) || got["queued_remaining"] != float64(0) || got["status"] != "cancelled" {
		t.Fatalf("%v", got)
	}
	if _, _, err = runCancelStitchExports(ctx, &cancelStitchExportsArgs{All: true}, ops); err == nil || !strings.Contains(err.Error(), "confirm_token") || cancelWrites != 1 {
		t.Fatalf("missing confirm: %v writes=%d", err, cancelWrites)
	}
	if _, _, err = runCancelStitchExports(ctx, &cancelStitchExportsArgs{DryRun: true}, ops); err == nil || counts != 2 {
		t.Fatalf("empty filter: %v", err)
	}
}

func TestExportSnapshotDocumentRejectsLegacyPlaceholders(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte("{}"), []byte("null"), []byte("[]"), []byte("{\"document\":{\"version\":0}}")} {
		if _, ok := exportSnapshotDocument(raw); ok {
			t.Errorf("placeholder unexpectedly treated as immutable snapshot: %s", raw)
		}
	}
}

func TestExportQueueFilterKindDefaults(t *testing.T) {
	if got := exportQueueFilterKind("", "", ""); got != "" {
		t.Fatalf("priority default %q", got)
	}
	if got := exportQueueFilterKind("export", "", ""); got != "export" {
		t.Fatalf("cancel default %q", got)
	}
	if got := exportQueueFilterKind("export", "frame", ""); got != "frame" {
		t.Fatalf("explicit kind %q", got)
	}
	if got := exportQueueFilterKind("export", "", "job-1"); got != "" {
		t.Fatalf("explicit job id %q", got)
	}
	if got := exportQueueFilterKind("export", "export", "job-1"); got != "" {
		t.Fatalf("explicit job id kept a kind filter %q", got)
	}
}

func TestExportQueueToolCallUsesRegisteredHandler(t *testing.T) {
	ctx := context.Background()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerExportQueueTools(srv, nil)
	userID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			ctx = withToken(ctx, &db.APIToken{ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, UserID: userID, Name: "test-bot", Scopes: []string{"mcp:read"}})
			return next(ctx, method, req)
		}
	})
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
	result, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "get_stitch_export", Arguments: map[string]any{"id": "bad"}})
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || !result.IsError || len(result.Content) == 0 {
		t.Fatalf("expected handler validation error, got %#v", result)
	}
}

func TestCancelFrameJobsSchema(t *testing.T) {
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
	tool := findTool(t, listed.Tools, "cancel_frame_jobs")
	if !strings.Contains(tool.Description, "mcp:write") || !strings.Contains(tool.Description, "dry_run") {
		t.Fatalf("description %q", tool.Description)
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
	for _, name := range []string{"older_than", "project_id", "dry_run"} {
		if _, ok := props[name]; !ok {
			t.Fatalf("schema missing %s: %s", name, raw)
		}
	}
	if req, ok := schema["required"].([]any); ok {
		for _, name := range req {
			switch name {
			case "older_than", "project_id", "dry_run":
				t.Fatalf("optional arg marked required: %v", req)
			}
		}
	}
	if strings.Contains(strings.ToLower(frameCancelUpdateSQL), "delete") || strings.Contains(frameCancelUpdateSQL, "videos") || strings.Contains(frameCancelUpdateSQL, "file_path") {
		t.Fatal(frameCancelUpdateSQL)
	}
	if !strings.Contains(frameCancelUpdateSQL, "status = 'cancelled'") || !strings.Contains(frameCancelWhereSQL, "COALESCE(render_kind, 'export') <> 'export'") || !strings.Contains(frameCancelWhereSQL, "status = 'queued'") {
		t.Fatal(frameCancelUpdateSQL)
	}
	if !strings.Contains(frameCancelWhereSQL, "$3::uuid IS NULL OR created_by = $3") {
		t.Fatal(frameCancelWhereSQL)
	}
	frameLaneCountSQL := movedQuery(t, "frameLaneCountSQL")
	if strings.Contains(frameLaneCountSQL, "export_queue_control") || !strings.Contains(frameLaneCountSQL, "EXTRACT(EPOCH") || !strings.Contains(frameLaneCountSQL, "COALESCE(render_kind, 'export') <> 'export'") {
		t.Fatal(frameLaneCountSQL)
	}
}

func TestCancelFrameJobsDryRunWritesNothing(t *testing.T) {
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	filter, err := parseFrameCancelFilter("30m", "", now)
	if err != nil || !filter.Before.Equal(now.Add(-30*time.Minute)) || filter.ProjectID != "" {
		t.Fatalf("filter=%+v err=%v", filter, err)
	}
	filter, err = parseFrameCancelFilter("1h30m", "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", now)
	if err != nil || filter.ProjectID == "" || !filter.Before.Equal(now.Add(-(time.Hour + 30*time.Minute))) {
		t.Fatalf("filter=%+v err=%v", filter, err)
	}
	if _, err = parseFrameCancelFilter("-1s", "", now); err == nil {
		t.Fatal("accepted a negative duration")
	}
	if _, err = parseFrameCancelFilter("tomorrow", "", now); err == nil {
		t.Fatal("accepted a bare word")
	}
	if _, err = parseFrameCancelFilter("", "not-a-uuid", now); err == nil {
		t.Fatal("accepted a bad project id")
	}
	open, err := parseFrameCancelFilter("", "", now)
	if err != nil || !open.Before.IsZero() || open.ProjectID != "" {
		t.Fatalf("open filter=%+v err=%v", open, err)
	}

	ownerID := "cccccccc-cccc-cccc-cccc-cccccccccccc"
	nonAdmin := exportq.Actor{UserID: ownerID}
	admin := exportq.Actor{UserID: ownerID, Admin: true}
	scoped := scopeFrameCancel(frameCancelFilter{}, nonAdmin)
	if scoped.Owner == nil || *scoped.Owner != ownerID {
		t.Fatalf("non-admin filter owner=%v", scoped.Owner)
	}
	if args := frameCancelArgs(scoped); len(args) != 3 || args[2] != ownerID {
		t.Fatalf("non-admin args=%v", args)
	}
	if unrestricted := scopeFrameCancel(frameCancelFilter{Owner: &ownerID}, admin); unrestricted.Owner != nil {
		t.Fatal("admin filter carried an owner")
	}
	if args := frameCancelArgs(scopeFrameCancel(frameCancelFilter{}, admin)); len(args) != 3 || args[2] != nil {
		t.Fatalf("admin args=%v", args)
	}

	counts, writes := 0, 0
	var seen frameCancelFilter
	ops := frameCancelOps{
		Count: func(_ context.Context, f frameCancelFilter) (int, error) {
			counts++
			seen = f
			return 3, nil
		},
		Cancel: func(_ context.Context, f frameCancelFilter) (int, error) {
			writes++
			seen = f
			return 3, nil
		},
	}
	if _, _, err = runCancelFrameJobs(context.Background(), nonAdmin, &cancelFrameJobsArgs{DryRun: true}, ops); err == nil || !strings.Contains(err.Error(), "mcp:write") || counts != 0 || writes != 0 {
		t.Fatalf("unauthenticated dry run: %v counts=%d writes=%d", err, counts, writes)
	}
	ctx := withToken(context.Background(), &db.APIToken{Name: "fixture", Scopes: []string{"mcp:write"}})
	res, _, err := runCancelFrameJobs(ctx, nonAdmin, &cancelFrameJobsArgs{DryRun: true, OlderThan: "30m"}, ops)
	if err != nil || counts != 1 || writes != 0 || !seen.Before.Equal(time.Time{}) && seen.Before.After(time.Now()) {
		t.Fatalf("dry run err=%v counts=%d writes=%d seen=%+v", err, counts, writes, seen)
	}
	if seen.Before.IsZero() {
		t.Fatal("dry run dropped older_than")
	}
	if seen.Owner == nil || *seen.Owner != ownerID {
		t.Fatalf("dry run owner=%v", seen.Owner)
	}
	got := toolObject(t, res)
	if got["dry_run"] != true || got["count"] != float64(3) || got["status"] != "would_cancel" {
		t.Fatalf("%v", got)
	}
	res, _, err = runCancelFrameJobs(ctx, admin, &cancelFrameJobsArgs{DryRun: true}, ops)
	if err != nil || counts != 2 || writes != 0 || seen.Owner != nil {
		t.Fatalf("admin dry run err=%v counts=%d writes=%d owner=%v", err, counts, writes, seen.Owner)
	}
	got = toolObject(t, res)
	if got["dry_run"] != true || got["count"] != float64(3) || got["status"] != "would_cancel" {
		t.Fatalf("%v", got)
	}
	project := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	res, _, err = runCancelFrameJobs(ctx, nonAdmin, &cancelFrameJobsArgs{ProjectID: project}, ops)
	if err != nil || counts != 2 || writes != 1 || seen.Owner == nil || *seen.Owner != ownerID || seen.ProjectID != project {
		t.Fatalf("write err=%v counts=%d writes=%d seen=%+v", err, counts, writes, seen)
	}
	got = toolObject(t, res)
	if got["dry_run"] != false || got["count"] != float64(3) || got["status"] != "cancelled" {
		t.Fatalf("%v", got)
	}
	read := withToken(context.Background(), &db.APIToken{Name: "fixture", Scopes: []string{"mcp:read"}})
	if _, _, err = runCancelFrameJobs(read, nonAdmin, &cancelFrameJobsArgs{DryRun: true}, ops); err == nil || !strings.Contains(err.Error(), "mcp:write") || writes != 1 {
		t.Fatalf("read-only: %v writes=%d", err, writes)
	}
}

func statusOf(jobs []exportCancelJob, id string) string {
	for _, job := range jobs {
		if job.ID == id {
			return job.Status
		}
	}
	return ""
}
