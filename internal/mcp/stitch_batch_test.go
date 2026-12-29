package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestRenderRequestWrappersDecodeOuterFieldsAndExplicitHighlightOff(t *testing.T) {
	t.Run("single export", func(t *testing.T) {
		var args stitchExportArgs
		if err := json.Unmarshal([]byte(`{"project_id":"p","revision":9,"operation_key":"k","format":"webm","word_highlight":false,"censor":{"enabled":false}}`), &args); err != nil {
			t.Fatal(err)
		}
		if args.ProjectID != "p" || args.Revision == nil || *args.Revision != 9 || args.OperationKey != "k" || args.Censor == nil || args.Format != "webm" {
			t.Fatalf("outer fields were lost: %+v", args)
		}
		if opts := args.options(); !opts.WordHighlightSet || opts.WordHighlight {
			t.Fatalf("explicit false was lost: %+v", opts)
		}
	})
	t.Run("batch export", func(t *testing.T) {
		var args stitchExportBatchArgs
		if err := json.Unmarshal([]byte(`{"project_ids":["p"],"revision":10,"operation_key":"bk","format":"webm","word_highlight":false,"censor":{"enabled":false}}`), &args); err != nil {
			t.Fatal(err)
		}
		if len(args.ProjectIDs) != 1 || args.Revision == nil || *args.Revision != 10 || args.OperationKey != "bk" || args.Censor == nil || args.Format != "webm" {
			t.Fatalf("outer fields were lost: %+v", args)
		}
		if opts := args.options(); !opts.WordHighlightSet || opts.WordHighlight {
			t.Fatalf("explicit false was lost: %+v", opts)
		}
	})
	t.Run("nested batch settings", func(t *testing.T) {
		var args batchExportArgs
		if err := json.Unmarshal([]byte(`{"project_ids":["p"],"settings":{"revision":11,"operation_key":"nk","format":"webm","word_highlight":false,"censor":{"enabled":false}}}`), &args); err != nil {
			t.Fatal(err)
		}
		if len(args.ProjectIDs) != 1 || args.Settings == nil || args.Settings.Revision == nil || *args.Settings.Revision != 11 || args.Settings.OperationKey != "nk" || args.Settings.Censor == nil || args.Settings.Format != "webm" {
			t.Fatalf("outer/nested fields were lost: %+v", args)
		}
		if args.Settings.WordHighlight == nil || *args.Settings.WordHighlight {
			t.Fatalf("explicit false was lost: %+v", args.Settings)
		}
	})
}

func TestDefaultBatchKeyIncludesPartialCensorOverrides(t *testing.T) {
	off := false
	on := true
	zero := float64(0)
	base := stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "burn", Scope: "all"}
	withOff := base
	withOff.CensorPatch = &stitch.CensorOverrides{Enabled: &off, PadMS: &zero}
	withOn := base
	withOn.CensorPatch = &stitch.CensorOverrides{Enabled: &on, PadMS: &zero}
	if defaultBatchKey([]string{"project"}, withOff) == defaultBatchKey([]string{"project"}, base) {
		t.Fatal("explicit partial censor override did not affect generated idempotency key")
	}
	if defaultBatchKey([]string{"project"}, withOff) == defaultBatchKey([]string{"project"}, withOn) {
		t.Fatal("distinct explicit censor values collided in generated idempotency key")
	}
}

func TestStitchBatchToolsRegisteredAndOffLive(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerStitchEditorRenderTools(srv, nil)
	registerExportQueueTools(srv, nil)
	names := listedToolDescriptions(t, srv)
	for _, name := range []string{"stitch_export_batch", "stitch_list_exports"} {
		desc, ok := names[name]
		if !ok {
			t.Fatalf("missing %s", name)
		}
		if _, listed := liveMCPToolAllowlist()[name]; listed {
			t.Fatalf("%s is on the Live allowlist", name)
		}
		if strings.Contains(desc, "https://") || strings.Contains(desc, "http://") {
			t.Fatalf("%s invented a public URL: %s", name, desc)
		}
		_ = desc
	}
	if !strings.Contains(names["stitch_export_batch"], "mcp:write") || !strings.Contains(names["stitch_export_batch"], "folder_id") || !strings.Contains(names["stitch_export_batch"], "operation_key") {
		t.Fatalf("export description %q", names["stitch_export_batch"])
	}
	listDesc := names["stitch_list_exports"]
	if !strings.Contains(listDesc, "mcp:read") || !strings.Contains(listDesc, "page size") || !strings.Contains(listDesc, "preview") {
		t.Fatalf("list description %q", listDesc)
	}
	live := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerStitchEditorRenderTools(live, nil)
	registerExportQueueTools(live, nil)
	live.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	listed := listedToolDescriptions(t, live)
	for _, name := range []string{"stitch_export_batch", "stitch_list_exports"} {
		if _, ok := listed[name]; ok {
			t.Fatalf("Live catalog exposed %s", name)
		}
	}
	if _, ok := listed["stitch_export"]; !ok {
		t.Fatal("Live catalog hid stitch_export")
	}
}

func TestExportQueueToolCompatibilityNamesRegistered(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerExportQueueTools(srv, nil)
	names := listedToolDescriptions(t, srv)
	for _, name := range []string{
		"stitch_list_exports", "get_stitch_export_queue", "get_stitch_export",
		"set_stitch_export_priority", "cancel_stitch_exports", "retry_stitch_exports", "delete_stitch_export",
		"retry_stitch_export", "reorder_stitch_exports", "move_stitch_export",
		"set_stitch_export_worker", "pause_stitch_worker", "resume_stitch_worker",
		"set_stitch_concurrency",
	} {
		if _, ok := names[name]; !ok {
			t.Errorf("missing export queue tool %q", name)
		}
	}
	if !strings.Contains(names["stitch_list_exports"], "page size") {
		t.Errorf("list tool description lost paging guidance: %s", names["stitch_list_exports"])
	}
	const deleteSentence = "Deletes the rendered file and the export record. It does not touch YouTube or any project."
	if !strings.Contains(names["delete_stitch_export"], deleteSentence) {
		t.Fatalf("delete tool description: %s", names["delete_stitch_export"])
	}
}

func TestStitchBatchExportRequiresWriteAndSelectors(t *testing.T) {
	fn := stitchExportBatchMCP(nil)
	rev := int64(2)
	project := uuid.NewString()
	args := &stitchExportBatchArgs{ProjectIDs: []string{project}, Revision: &rev, OperationKey: "wave", RenderOptions: stitch.RenderOptions{Format: "mp4", Quality: "high"}}
	if _, _, err := fn(context.Background(), nil, args); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("missing token: %v", err)
	}
	read := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:read"}})
	if _, _, err := fn(read, nil, args); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("read-only: %v", err)
	}
	write := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:write"}})
	if _, _, err := fn(write, nil, nil); err == nil || !strings.Contains(err.Error(), "operation_key") {
		t.Fatalf("nil args: %v", err)
	}
	badRev := int64(-1)
	if _, _, err := fn(write, nil, &stitchExportBatchArgs{ProjectIDs: []string{project}, Revision: &badRev, OperationKey: "wave"}); err == nil || !strings.Contains(err.Error(), "operation_key") {
		t.Fatalf("revision: %v", err)
	}
	longKey := strings.Repeat("k", 201)
	if _, _, err := fn(write, nil, &stitchExportBatchArgs{ProjectIDs: []string{project}, Revision: &rev, OperationKey: longKey}); err == nil || !strings.Contains(err.Error(), "operation_key") {
		t.Fatalf("long key: %v", err)
	}
	if _, _, err := fn(write, nil, &stitchExportBatchArgs{Revision: &rev, OperationKey: "wave"}); err == nil || !strings.Contains(err.Error(), "project_ids or folder_id") {
		t.Fatalf("missing selector: %v", err)
	}
	if _, _, err := fn(write, nil, &stitchExportBatchArgs{ProjectIDs: []string{project}, FolderID: uuid.NewString(), Revision: &rev, OperationKey: "wave"}); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("both selectors: %v", err)
	}
	ids := make([]string, 21)
	for i := range ids {
		ids[i] = uuid.NewString()
	}
	if _, _, err := fn(write, nil, &stitchExportBatchArgs{ProjectIDs: ids, Revision: &rev, OperationKey: "wave"}); err == nil || !strings.Contains(err.Error(), "at most 20") {
		t.Fatalf("too many: %v", err)
	}
	if _, _, err := fn(write, nil, &stitchExportBatchArgs{FolderID: "not-a-folder", Revision: &rev, OperationKey: "wave"}); err == nil || !strings.Contains(err.Error(), "invalid folder_id") {
		t.Fatalf("folder: %v", err)
	}
	if _, _, err := fn(write, nil, args); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("nil db: %v", err)
	}
	if _, _, err := fn(write, nil, &stitchExportBatchArgs{FolderID: uuid.NewString(), Revision: &rev, OperationKey: "wave"}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("nil db folder: %v", err)
	}
}

func TestStitchBatchExportPartialFailureKeepsQueuedJobs(t *testing.T) {
	first := "11111111-1111-1111-1111-111111111111"
	second := "22222222-2222-2222-2222-222222222222"
	third := "AAAAAAAA-AAAA-AAAA-AAAA-AAAAAAAAAAAA"
	rev := int64(4)
	targets, folder, revision, key, opts, err := normalizeStitchExportBatchArgs(&stitchExportBatchArgs{
		ProjectIDs:   []string{first, "not-a-uuid", second, third, strings.ToLower(third)},
		Revision:     &rev,
		OperationKey: "wave",
		RenderOptions: stitch.RenderOptions{
			Format:  "mp4",
			Quality: "high",
		},
	})
	if err != nil || folder != "" || revision != 4 || key != "wave" || opts.Format != "mp4" {
		t.Fatalf("normalize folder=%q rev=%d key=%q opts=%+v err=%v targets=%+v", folder, revision, key, opts, err, targets)
	}
	if len(targets) != 4 {
		t.Fatalf("targets=%+v", targets)
	}
	if targets[0].ProjectID != first || targets[1].ProjectID != "not-a-uuid" || !targets[1].Invalid || targets[3].ProjectID != strings.ToLower(third) {
		t.Fatalf("targets=%+v", targets)
	}
	fake := &fakeStitchExportQueue{fail: map[string]error{second: errors.New("sources missing")}}
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	jobs := runStitchExportBatch(context.Background(), fake, owner, targets, revision, key, opts, false)
	if len(jobs) != 4 {
		t.Fatalf("jobs=%v", jobs)
	}
	if jobs[0]["project_id"] != first || jobs[0]["status"] != "queued" || jobs[0]["job_id"] == "" {
		t.Fatalf("first=%v", jobs[0])
	}
	if _, ok := jobs[0]["error"]; ok {
		t.Fatalf("first error=%v", jobs[0])
	}
	if jobs[1]["error"] != "invalid project_id" {
		t.Fatalf("invalid=%v", jobs[1])
	}
	if _, ok := jobs[1]["job_id"]; ok {
		t.Fatalf("invalid job id=%v", jobs[1])
	}
	if jobs[2]["project_id"] != second || jobs[2]["error"] != "sources missing" {
		t.Fatalf("second=%v", jobs[2])
	}
	if _, ok := jobs[2]["job_id"]; ok {
		t.Fatalf("failed job still returned an id: %v", jobs[2])
	}
	if jobs[3]["project_id"] != strings.ToLower(third) || jobs[3]["status"] != "queued" {
		t.Fatalf("third=%v", jobs[3])
	}
	wantKeys := []string{
		stitchBatchOperationKey("wave", first),
		stitchBatchOperationKey("wave", second),
		stitchBatchOperationKey("wave", strings.ToLower(third)),
	}
	if strings.Join(fake.keys, ",") != strings.Join(wantKeys, ",") {
		t.Fatalf("keys=%v", fake.keys)
	}
	if fake.opts.Format != "mp4" || fake.opts.Quality != "high" || fake.enables != 3 {
		t.Fatalf("enables=%d opts=%+v", fake.enables, fake.opts)
	}
}

func TestStitchBatchListExportsFieldsAndLimit(t *testing.T) {
	if clampStitchListExportLimit(0) != 20 || clampStitchListExportLimit(-3) != 20 || clampStitchListExportLimit(50) != 50 || clampStitchListExportLimit(51) != 50 || clampStitchListExportLimit(1) != 1 {
		t.Fatalf("limits %d %d %d %d %d", clampStitchListExportLimit(0), clampStitchListExportLimit(-3), clampStitchListExportLimit(50), clampStitchListExportLimit(51), clampStitchListExportLimit(1))
	}
	listCallerStitchRenderJobsSQL := movedQuery(t, "listCallerStitchRenderJobsSQL")
	sql := strings.ToLower(listCallerStitchRenderJobsSQL)
	for _, part := range []string{"created_by", "export", "preview", "frame", "order by created_at desc", "progress_pct", "limit"} {
		if !strings.Contains(sql, part) {
			t.Fatalf("query missing %s: %s", part, listCallerStitchRenderJobsSQL)
		}
	}
	selectSQL := sql
	if i := strings.Index(sql, "from stitch_jobs"); i >= 0 {
		selectSQL = sql[:i]
	}
	if !strings.Contains(selectSQL, "created_at") {
		t.Fatalf("select omits created_at: %s", listCallerStitchRenderJobsSQL)
	}
	if strings.Contains(sql, "delete") || strings.Contains(sql, "update") {
		t.Fatal(listCallerStitchRenderJobsSQL)
	}
	dir := t.TempDir()
	readyPath := filepath.Join(dir, "episode.mp4")
	if err := os.WriteFile(readyPath, []byte("abcd"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	readyID := pgtype.UUID{Bytes: uuid.MustParse("33333333-3333-3333-3333-333333333333"), Valid: true}
	projectID := pgtype.UUID{Bytes: uuid.MustParse("44444444-4444-4444-4444-444444444444"), Valid: true}
	processingID := pgtype.UUID{Bytes: uuid.MustParse("55555555-5555-5555-5555-555555555555"), Valid: true}
	frameID := pgtype.UUID{Bytes: uuid.MustParse("66666666-6666-6666-6666-666666666666"), Valid: true}
	readyAt := time.Date(2026, 10, 14, 15, 4, 5, 0, time.FixedZone("CDT", -5*60*60))
	payload := stitchListExportsPayload([]stitchExportListRow{
		{ID: readyID, ProjectID: projectID, Kind: "export", Status: "ready", Progress: 100, FilePath: readyPath, Format: "mp4", CreatedAt: readyAt},
		{ID: processingID, ProjectID: projectID, Kind: "preview", Status: "processing", Progress: 15, FilePath: filepath.Join(dir, "missing.webm"), Format: "webm", CreatedAt: readyAt.Add(time.Minute)},
		{ID: frameID, ProjectID: projectID, Kind: "frame", Status: "ready", Progress: 100, FilePath: filepath.Join(dir, "nested"), Format: "mp4", CreatedAt: readyAt.Add(2 * time.Minute)},
	})
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "http://") || strings.Contains(text, "https://") {
		t.Fatal(text)
	}
	note, _ := payload["note"].(string)
	if !strings.Contains(note, "bearer token") || !strings.Contains(note, "/api/stitch/") || !strings.Contains(note, "browser session") {
		t.Fatalf("note=%q", note)
	}
	jobs, _ := payload["jobs"].([]map[string]any)
	if len(jobs) != 3 {
		t.Fatalf("jobs=%v", payload["jobs"])
	}
	if jobs[0]["size_bytes"] != int64(4) || jobs[0]["mime"] != "video/mp4" || jobs[0]["progress"] != int32(100) || jobs[0]["kind"] != "export" || jobs[0]["created_at"] != "2026-10-14T20:04:05Z" {
		t.Fatalf("ready=%v", jobs[0])
	}
	if !strings.Contains(text, `"created_at":"2026-10-14T20:04:05Z"`) || jobs[1]["created_at"] != "2026-10-14T20:05:05Z" || jobs[2]["created_at"] != "2026-10-14T20:06:05Z" {
		t.Fatalf("created_at json %s", text)
	}
	asset, _ := jobs[0]["asset_url"].(string)
	if asset != "/api/stitch/"+uuidString(readyID)+"/stream" {
		t.Fatalf("asset=%q", asset)
	}
	if _, ok := jobs[1]["size_bytes"]; ok || jobs[1]["mime"] != "video/webm" {
		t.Fatalf("missing file=%v", jobs[1])
	}
	if _, ok := jobs[1]["asset_url"]; ok {
		t.Fatalf("processing asset=%v", jobs[1])
	}
	if _, ok := jobs[2]["size_bytes"]; ok || jobs[2]["mime"] != "image/png" {
		t.Fatalf("frame=%v", jobs[2])
	}
	if _, ok := jobs[2]["asset_url"]; !ok {
		t.Fatal("ready frame omitted asset_url")
	}
	fn := stitchListExportsMCP(nil)
	if _, _, err := fn(context.Background(), nil, &stitchListExportsArgs{}); err == nil || !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("anon: %v", err)
	}
	read := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:read"}})
	if _, _, err := fn(read, nil, &stitchListExportsArgs{Limit: 99}); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("nil db: %v", err)
	}
}

type fakeStitchExportQueue struct {
	fail      map[string]error
	enableErr map[string]error
	revErr    map[string]error
	revs      map[string]int64
	keys      []string
	opts      stitch.RenderOptions
	enables   int
	queues    int
	revisions int
}

func (f *fakeStitchExportQueue) Enable(_ context.Context, _, project pgtype.UUID) (stitch.Snapshot, error) {
	f.enables++
	if err := f.enableErr[uuidString(project)]; err != nil {
		return stitch.Snapshot{}, err
	}
	return stitch.Snapshot{}, nil
}

func (f *fakeStitchExportQueue) ProjectRevision(_ context.Context, _, project pgtype.UUID) (int64, error) {
	f.revisions++
	id := uuidString(project)
	if err := f.revErr[id]; err != nil {
		return 0, err
	}
	if rev, ok := f.revs[id]; ok {
		return rev, nil
	}
	return 0, stitch.ErrNotFound
}

func (f *fakeStitchExportQueue) QueueExport(_ context.Context, _, project pgtype.UUID, _ int64, key string, opts stitch.RenderOptions) (stitch.RenderJob, error) {
	f.queues++
	f.keys = append(f.keys, key)
	f.opts = opts
	if err := f.fail[uuidString(project)]; err != nil {
		return stitch.RenderJob{}, err
	}
	return stitch.RenderJob{ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, ProjectID: project, Status: "queued"}, nil
}

func TestStitchExportListItemCreatedAt(t *testing.T) {
	zero := stitchExportListItem(stitchExportListRow{})
	got, ok := zero["created_at"]
	if !ok || got != "" {
		t.Fatalf("zero created_at %#v present %v", got, ok)
	}
	raw, err := json.Marshal(zero)
	if err != nil || !strings.Contains(string(raw), `"created_at":""`) {
		t.Fatalf("zero json %s %v", raw, err)
	}
	at := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	item := stitchExportListItem(stitchExportListRow{CreatedAt: at, Kind: "export", Format: "mp4"})
	if _, ok = item["created_at"]; !ok || item["created_at"] != "2026-10-14T12:00:00Z" {
		t.Fatalf("created_at %#v", item["created_at"])
	}
}

func TestStitchExportBatchDryRunDoesNotQueue(t *testing.T) {
	first := "11111111-1111-1111-1111-111111111111"
	second := "22222222-2222-2222-2222-222222222222"
	rev := int64(4)
	write := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:write"}})
	read := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:read"}})
	args := &stitchExportBatchArgs{
		ProjectIDs:    []string{first, "not-a-uuid", second},
		Revision:      &rev,
		OperationKey:  "wave",
		DryRun:        true,
		RenderOptions: stitch.RenderOptions{Format: "mp4", Quality: "high"},
	}
	if _, _, err := stitchExportBatchMCP(nil)(context.Background(), nil, args); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("anon: %v", err)
	}
	if _, _, err := stitchExportBatchMCP(nil)(read, nil, args); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("read: %v", err)
	}
	if _, _, err := stitchExportBatchMCP(nil)(write, nil, &stitchExportBatchArgs{DryRun: true}); err == nil || !strings.Contains(err.Error(), "operation_key") {
		t.Fatalf("bad args: %v", err)
	}
	if _, _, err := stitchExportBatchMCP(nil)(write, nil, args); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("nil db: %v", err)
	}
	if _, _, err := stitchExportBatchMCP(nil)(write, nil, &stitchExportBatchArgs{FolderID: uuid.NewString(), Revision: &rev, OperationKey: "wave", DryRun: true}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("nil db folder: %v", err)
	}

	fake := &fakeStitchExportQueue{
		revs: map[string]int64{first: 1, second: 2},
		fail: map[string]error{second: errors.New("sources missing")},
	}
	res, _, err := stitchExportBatchCall(write, nil, args, fake)
	if err != nil || fake.queues != 0 || fake.enables != 0 || len(fake.keys) != 0 {
		t.Fatalf("dry_run err=%v queues=%d enables=%d keys=%v", err, fake.queues, fake.enables, fake.keys)
	}
	if fake.revisions != 2 {
		t.Fatalf("revisions=%d", fake.revisions)
	}
	jobs := objectJobs(t, assertWould(t, res, wouldEnqueue))
	if len(jobs) != 3 {
		t.Fatalf("jobs=%v", jobs)
	}
	if jobs[0]["project_id"] != first || jobs[0]["status"] != wouldEnqueue || jobs[0]["revision"] != float64(rev) {
		t.Fatalf("first=%v", jobs[0])
	}
	if _, ok := jobs[0]["job_id"]; ok || jobs[0]["error"] != nil {
		t.Fatalf("first queued=%v", jobs[0])
	}
	if jobs[1]["project_id"] != "not-a-uuid" || jobs[1]["error"] != "invalid project_id" {
		t.Fatalf("invalid=%v", jobs[1])
	}
	if jobs[2]["project_id"] != second || jobs[2]["status"] != wouldEnqueue || jobs[2]["error"] != nil {
		t.Fatalf("second=%v", jobs[2])
	}

	unknown := &fakeStitchExportQueue{
		revs:   map[string]int64{first: 1},
		revErr: map[string]error{second: stitch.ErrNotFound},
	}
	res, _, err = stitchExportBatchCall(write, nil, args, unknown)
	if err != nil || unknown.queues != 0 || unknown.enables != 0 {
		t.Fatalf("unknown err=%v queues=%d enables=%d", err, unknown.queues, unknown.enables)
	}
	jobs = objectJobs(t, assertWould(t, res, wouldEnqueue))
	if jobs[0]["status"] != wouldEnqueue || jobs[2]["error"] != stitch.ErrNotFound.Error() {
		t.Fatalf("unknown jobs=%v", jobs)
	}

	live := &fakeStitchExportQueue{fail: map[string]error{second: errors.New("sources missing")}}
	res, _, err = stitchExportBatchCall(write, nil, &stitchExportBatchArgs{
		ProjectIDs:    []string{first, "not-a-uuid", second},
		Revision:      &rev,
		OperationKey:  "wave",
		RenderOptions: stitch.RenderOptions{Format: "mp4", Quality: "high"},
	}, live)
	if err != nil || live.queues != 2 || live.enables != 2 || live.revisions != 0 {
		t.Fatalf("write err=%v queues=%d enables=%d revisions=%d", err, live.queues, live.enables, live.revisions)
	}
	body := toolObject(t, res)
	if body["dry_run"] == true || body["status"] == wouldEnqueue {
		t.Fatalf("real=%v", body)
	}
	wrote := objectJobs(t, body)
	if wrote[0]["status"] != "queued" || wrote[0]["job_id"] == "" || wrote[2]["error"] != "sources missing" {
		t.Fatalf("wrote=%v", wrote)
	}
}

func TestBatchExportDryRunDoesNotQueue(t *testing.T) {
	first := "11111111-1111-1111-1111-111111111111"
	second := "22222222-2222-2222-2222-222222222222"
	write := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:write"}})
	read := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:read"}})
	dry := &batchExportArgs{ProjectIDs: []string{first, "not-a-uuid", second}, DryRun: true}
	if _, _, err := batchExportMCP(nil)(context.Background(), nil, dry); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("anon: %v", err)
	}
	if _, _, err := batchExportMCP(nil)(read, nil, dry); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("read: %v", err)
	}
	if _, _, err := batchExportMCP(nil)(write, nil, &batchExportArgs{DryRun: true}); err == nil || !strings.Contains(err.Error(), "project_ids") {
		t.Fatalf("missing ids: %v", err)
	}
	if _, _, err := batchExportMCP(nil)(write, nil, dry); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("nil db: %v", err)
	}

	fake := &fakeStitchExportQueue{
		revs: map[string]int64{first: 9, second: 3},
		fail: map[string]error{second: errors.New("sources missing")},
	}
	res, _, err := batchExportCall(write, nil, dry, fake)
	if err != nil || fake.queues != 0 || fake.enables != 0 || len(fake.keys) != 0 {
		t.Fatalf("dry_run err=%v queues=%d enables=%d keys=%v", err, fake.queues, fake.enables, fake.keys)
	}
	if fake.revisions != 2 {
		t.Fatalf("revisions=%d", fake.revisions)
	}
	jobs := objectJobs(t, assertWould(t, res, wouldEnqueue))
	if len(jobs) != 3 {
		t.Fatalf("jobs=%v", jobs)
	}
	if jobs[0]["project_id"] != first || jobs[0]["status"] != wouldEnqueue || jobs[0]["revision"] != float64(9) {
		t.Fatalf("first=%v", jobs[0])
	}
	if _, ok := jobs[0]["job_id"]; ok {
		t.Fatalf("job id=%v", jobs[0])
	}
	if jobs[1]["error"] != "invalid project_id" {
		t.Fatalf("invalid=%v", jobs[1])
	}
	if jobs[2]["project_id"] != second || jobs[2]["status"] != wouldEnqueue || jobs[2]["revision"] != float64(3) || jobs[2]["error"] != nil {
		t.Fatalf("second=%v", jobs[2])
	}

	unknown := &fakeStitchExportQueue{
		revs:   map[string]int64{first: 8},
		revErr: map[string]error{second: stitch.ErrNotFound},
	}
	res, _, err = batchExportCall(write, nil, dry, unknown)
	if err != nil || unknown.queues != 0 || unknown.enables != 0 {
		t.Fatalf("unknown err=%v queues=%d enables=%d", err, unknown.queues, unknown.enables)
	}
	jobs = objectJobs(t, assertWould(t, res, wouldEnqueue))
	if jobs[0]["status"] != wouldEnqueue || jobs[0]["revision"] != float64(8) || jobs[2]["error"] != stitch.ErrNotFound.Error() {
		t.Fatalf("unknown jobs=%v", jobs)
	}

	rev := int64(4)
	explicit := &fakeStitchExportQueue{
		revs:   map[string]int64{first: 9},
		revErr: map[string]error{second: stitch.ErrNotFound},
	}
	res, _, err = batchExportCall(write, nil, &batchExportArgs{
		ProjectIDs: []string{first, "not-a-uuid", second},
		Settings:   &batchExportSettings{Revision: &rev, RenderOptions: stitch.RenderOptions{Format: "webm"}},
		DryRun:     true,
	}, explicit)
	if err != nil || explicit.queues != 0 || explicit.enables != 0 || explicit.revisions != 2 {
		t.Fatalf("explicit err=%v queues=%d enables=%d revisions=%d", err, explicit.queues, explicit.enables, explicit.revisions)
	}
	jobs = objectJobs(t, assertWould(t, res, wouldEnqueue))
	if len(jobs) != 3 || jobs[0]["revision"] != float64(4) || jobs[0]["status"] != wouldEnqueue || jobs[1]["error"] != "invalid project_id" || jobs[2]["error"] != stitch.ErrNotFound.Error() {
		t.Fatalf("explicit jobs=%v", jobs)
	}

	live := &fakeStitchExportQueue{revs: map[string]int64{first: 8}}
	res, _, err = batchExportCall(write, nil, &batchExportArgs{ProjectIDs: []string{first, "not-a-uuid"}}, live)
	if err != nil || live.queues != 1 || live.enables != 1 || live.revisions != 1 {
		t.Fatalf("write err=%v queues=%d enables=%d revisions=%d", err, live.queues, live.enables, live.revisions)
	}
	if live.opts.Format != "" || live.opts.Quality != "" || live.opts.CaptionMode != "" || live.opts.Scope != "" {
		t.Fatalf("batch request should leave omitted settings for the shared project resolver: %+v", live.opts)
	}
	if len(live.keys) != 1 || !strings.HasPrefix(live.keys[0], "batch-export:") {
		t.Fatalf("keys=%v", live.keys)
	}
	body := toolObject(t, res)
	if body["dry_run"] == true {
		t.Fatalf("real=%v", body)
	}
	wrote := objectJobs(t, body)
	if wrote[0]["status"] != "queued" || wrote[0]["job_id"] == "" || wrote[1]["error"] != "invalid project_id" {
		t.Fatalf("wrote=%v", wrote)
	}
}

func objectJobs(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	raw, ok := body["jobs"].([]any)
	if !ok {
		t.Fatalf("jobs=%T %v", body["jobs"], body)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		job, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("%T", item)
		}
		out = append(out, job)
	}
	return out
}
