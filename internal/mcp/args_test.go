package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

const (
	aliasVideoA = "11111111-1111-4111-8111-111111111111"
	aliasVideoB = "22222222-2222-4222-8222-222222222222"
)

func TestApplyArgAliasesCopyConflictAndEqual(t *testing.T) {
	rules := []aliasRule{{Alias: "id", Canonical: "video_id"}}
	got, err := applyArgAliases([]byte(`{"id":"`+aliasVideoA+`","start":1}`), rules)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(got, &obj); err != nil {
		t.Fatal(err)
	}
	if obj["video_id"] != aliasVideoA || obj["id"] != nil {
		t.Fatalf("copy %+v", obj)
	}
	if _, err := applyArgAliases([]byte(`{"id":"`+aliasVideoA+`","video_id":"`+aliasVideoB+`"}`), rules); err == nil || !strings.Contains(err.Error(), "id and video_id differ") {
		t.Fatalf("conflict %v", err)
	}
	same, err := applyArgAliases([]byte(`{"id":" `+aliasVideoA+` ","video_id":"`+aliasVideoA+`"}`), rules)
	if err != nil {
		t.Fatal(err)
	}
	obj = map[string]any{}
	if err := json.Unmarshal(same, &obj); err != nil {
		t.Fatal(err)
	}
	if obj["video_id"] != aliasVideoA || obj["id"] != nil {
		t.Fatalf("equal %+v", obj)
	}
	blank, err := applyArgAliases([]byte(`{"id":"`+aliasVideoA+`","video_id":"  "}`), rules)
	if err != nil {
		t.Fatal(err)
	}
	obj = map[string]any{}
	if err := json.Unmarshal(blank, &obj); err != nil {
		t.Fatal(err)
	}
	if obj["video_id"] != aliasVideoA || obj["id"] != nil {
		t.Fatalf("blank canonical %+v", obj)
	}
}

func TestGetVideoSchemaAlias(t *testing.T) {
	schema := toolSchema(t, "get_video")
	props := schemaProps(t, schema)
	if props["id"] == nil || props["video_id"] == nil {
		t.Fatalf("get_video schema %#v", props)
	}
	required := requiredSet(schema)
	if !required["id"] || required["video_id"] {
		t.Fatalf("required %v", required)
	}
}

func TestListIngestJobsSchemaLimitCursor(t *testing.T) {
	schema := toolSchema(t, "list_ingest_jobs")
	props := schemaProps(t, schema)
	for _, name := range []string{"limit", "cursor", "dedupe", "video_id", "id"} {
		if props[name] == nil {
			t.Fatalf("missing %s in %#v", name, props)
		}
	}
	required := requiredSet(schema)
	for _, name := range []string{"limit", "cursor", "dedupe", "video_id", "id"} {
		if required[name] {
			t.Fatalf("%s should be optional: %v", name, required)
		}
	}
}

func TestSetThumbnailTextSchemaFontSize(t *testing.T) {
	schema := toolSchema(t, "set_thumbnail_text")
	props := schemaProps(t, schema)
	if props["font_size"] == nil || props["size"] == nil {
		t.Fatalf("font size schema %#v", props)
	}
	if props["id"] == nil || props["thumbnail_id"] == nil || props["video_id"] != nil {
		t.Fatalf("set_thumbnail_text takes thumbnail_id/id and must not alias video_id: %#v", props)
	}
}

func TestNonVideoIDToolsDoNotAliasVideoID(t *testing.T) {
	for _, name := range []string{"get_creator", "analyze_creator", "get_channel", "list_channel_videos", "get_stitch_export"} {
		props := schemaProps(t, toolSchema(t, name))
		if props["video_id"] != nil {
			t.Fatalf("%s gained a video_id alias: %#v", name, props)
		}
	}
}

func TestVideoArgAliasesOnEveryTool(t *testing.T) {
	srv := newServer(nil)
	guardToolPanics(srv)
	bindings := map[string]aliasRule{}
	forEachServerTool(srv, func(tool *mcpsdk.Tool, _ *mcpsdk.ToolHandler) {
		if canonical, alias, ok := videoArgBinding(toolInputSchema(tool), tool.Name); ok {
			bindings[tool.Name] = aliasRule{Alias: alias, Canonical: canonical}
		}
	})
	if bindings["get_video"].Canonical != "id" || bindings["get_video"].Alias != "video_id" {
		t.Fatalf("get_video binding %+v", bindings["get_video"])
	}
	if bindings["get_video_readiness"].Canonical != "video_id" || bindings["get_video_readiness"].Alias != "id" {
		t.Fatalf("get_video_readiness binding %+v", bindings["get_video_readiness"])
	}
	if bindings["get_transcript"].Canonical != "id" {
		t.Fatalf("get_transcript binding %+v", bindings["get_transcript"])
	}
	for _, name := range []string{"get_creator", "analyze_creator", "get_channel", "set_thumbnail_text", "create_teaser"} {
		if _, ok := bindings[name]; ok {
			t.Fatalf("%s was treated as a video arg tool", name)
		}
	}
	if len(bindings) < 8 {
		t.Fatalf("video arg tools: %d", len(bindings))
	}
	cs := connectClient(t, srv)
	listed := listAllTools(t, cs)
	byName := map[string]*mcpsdk.Tool{}
	for _, tool := range listed {
		byName[tool.Name] = tool
	}
	for name, binding := range bindings {
		tool := byName[name]
		if tool == nil {
			t.Fatalf("listed tools missing %s", name)
		}
		schema := decodeSchema(t, tool)
		props := schemaProps(t, schema)
		if props["id"] == nil || props["video_id"] == nil {
			t.Fatalf("%s schema missing id and video_id", name)
		}
		required := requiredSet(schema)
		if required[binding.Alias] {
			t.Fatalf("%s required the alias %s", name, binding.Alias)
		}
		for _, key := range []string{"id", "video_id"} {
			args := argsForVideoKey(schema, key, aliasVideoA)
			text := callToolText(t, cs, name, args)
			if strings.Contains(text, `validating "arguments"`) {
				t.Fatalf("%s {%s} rejected: %s", name, key, text)
			}
		}
		text := callToolText(t, cs, name, map[string]any{"id": aliasVideoA, "video_id": aliasVideoB})
		if !strings.Contains(text, "id and video_id differ") {
			t.Fatalf("%s conflict: %s", name, text)
		}
	}
}

func TestGetVideoAcceptsVideoIDAlias(t *testing.T) {
	srv := newServer(nil)
	cs := connectClient(t, srv)
	text := callToolText(t, cs, "get_video", map[string]any{"video_id": aliasVideoA})
	if strings.Contains(text, `validating "arguments"`) || !strings.Contains(text, "database is required") {
		t.Fatalf("get_video video_id: %s", text)
	}
}

func TestListIngestJobsAcceptsLimit(t *testing.T) {
	srv := newServer(nil)
	cs := connectClient(t, srv)
	text := callToolText(t, cs, "list_ingest_jobs", map[string]any{"limit": 5})
	if strings.Contains(text, `validating "arguments"`) || !strings.Contains(text, "database is required") {
		t.Fatalf("list_ingest_jobs limit: %s", text)
	}
}

func TestNormalizeIngestJobLimit(t *testing.T) {
	if normalizeIngestJobLimit(0) != 50 || normalizeIngestJobLimit(-3) != 50 {
		t.Fatal("default")
	}
	if normalizeIngestJobLimit(5) != 5 || normalizeIngestJobLimit(500) != 500 || normalizeIngestJobLimit(900) != 500 {
		t.Fatal("clamp")
	}
}

func TestIngestJobCursorRoundTrip(t *testing.T) {
	at := time.Date(2024, 5, 6, 7, 8, 9, 10, time.FixedZone("X", 3600))
	encoded := encodeIngestJobCursor(at, aliasVideoA)
	gotAt, gotID, err := decodeIngestJobCursor(encoded)
	if err != nil || gotID != aliasVideoA || !gotAt.Equal(at.UTC()) {
		t.Fatalf("cursor %v %s %v", gotAt, gotID, err)
	}
	if _, _, err := decodeIngestJobCursor("@@@"); err == nil || !strings.Contains(err.Error(), "invalid cursor") {
		t.Fatal(err)
	}
}

func TestCollapseIngestJobs(t *testing.T) {
	newer := time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC)
	older := newer.Add(-time.Minute)
	oldest := newer.Add(-2 * time.Minute)
	rows := []ingestJobRow{
		{ID: "a", CreatedAt: newer, URL: "https://x.com/foo/status/1", Kind: "video", Pool: "ingest", Item: map[string]any{"id": "a", "status": "queued"}},
		{ID: "b", CreatedAt: older, URL: "https://twitter.com/foo/status/1", Kind: "video", Pool: "ingest", Item: map[string]any{"id": "b", "status": "done"}},
		{ID: "c", CreatedAt: oldest, URL: "https://twitter.com/foo/status/1?s=1", Kind: "metadata", Pool: "ingest", Item: map[string]any{"id": "c"}},
		{ID: "d", CreatedAt: oldest, URL: "https://x.com/foo/status/1", Kind: "", Pool: "asset", Item: map[string]any{"id": "d"}},
		{ID: "e", CreatedAt: oldest, URL: "https://x.com/foo/status/1", Kind: "", Pool: "ingest", Item: map[string]any{"id": "e"}},
	}
	jobs, _, more := collapseIngestJobs(rows, true, 50, ingestJobDedupeScan)
	if more || len(jobs) != 4 {
		t.Fatalf("jobs %d more %v %#v", len(jobs), more, jobs)
	}
	if jobs[0]["id"] != "a" || jobs[0]["count"] != 2 || jobs[0]["kind"] != "video" {
		t.Fatalf("video group %#v", jobs[0])
	}
	if jobs[1]["id"] != "c" || jobs[1]["count"] != 1 || jobs[1]["kind"] != "metadata" {
		t.Fatalf("metadata group %#v", jobs[1])
	}
	kinds := map[string]int{}
	for _, job := range jobs[2:] {
		kinds[job["kind"].(string)]++
	}
	if kinds["asset"] != 1 || kinds["ingest"] != 1 {
		t.Fatalf("empty kind pools %#v", jobs)
	}
	page, cursor, pageMore := collapseIngestJobs(rows, false, 2, 3)
	if !pageMore || len(page) != 2 || cursor == nil || cursor.ID != "b" || page[0]["count"] != nil {
		t.Fatalf("page %#v cursor %#v more %v", page, cursor, pageMore)
	}
}

func TestVideoPublishFields(t *testing.T) {
	date := pgtype.Date{Time: time.Date(2024, 3, 5, 15, 0, 0, 0, time.FixedZone("X", 3600)), Valid: true}
	seconds := int32(90)
	got := videoPublishFields(&db.Video{UploadDate: date, DurationSeconds: &seconds})
	if got["published_at"] != "2024-03-05" || got["duration"] != int32(90) || len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if _, ok := videoPublishFields(&db.Video{})["published_at"]; ok {
		t.Fatal("invalid date")
	}
	if len(videoPublishFields(nil)) != 0 {
		t.Fatal("nil")
	}
	tech := videoTechnicalFields(&db.Video{UploadDate: date})
	if _, ok := tech["published_at"]; ok || tech["upload_date"] != "2024-03-05" {
		t.Fatalf("technical fields %+v", tech)
	}
}

func TestThumbnailTextSizePrefersSize(t *testing.T) {
	font := 48.0
	got, err := thumbnailFontSize(thumbnailTextSize(nil, &font))
	if err != nil || got == nil || *got != 48 {
		t.Fatalf("font_size %v %v", got, err)
	}
	got, err = thumbnailFontSize(thumbnailTextSize(36.0, &font))
	if err != nil || got == nil || *got != 36 {
		t.Fatalf("size wins %v %v", got, err)
	}
	got, err = thumbnailFontSize(thumbnailTextSize(nil, nil))
	if err != nil || got != nil {
		t.Fatalf("empty %v %v", got, err)
	}
}

func guardToolPanics(srv *mcpsdk.Server) {
	forEachServerTool(srv, func(_ *mcpsdk.Tool, handler *mcpsdk.ToolHandler) {
		if handler == nil || *handler == nil {
			return
		}
		orig := *handler
		*handler = func(ctx context.Context, req *mcpsdk.CallToolRequest) (res *mcpsdk.CallToolResult, err error) {
			defer func() {
				if rec := recover(); rec != nil {
					res = &mcpsdk.CallToolResult{}
					res.SetError(fmt.Errorf("handler ran: %v", rec))
				}
			}()
			return orig(ctx, req)
		}
	})
}

func connectClient(t *testing.T, srv *mcpsdk.Server) *mcpsdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "alias-test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func listAllTools(t *testing.T, cs *mcpsdk.ClientSession) []*mcpsdk.Tool {
	t.Helper()
	listed, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return listed.Tools
}

func toolSchema(t *testing.T, name string) map[string]any {
	t.Helper()
	srv := newServer(nil)
	cs := connectClient(t, srv)
	for _, tool := range listAllTools(t, cs) {
		if tool.Name == name {
			return decodeSchema(t, tool)
		}
	}
	t.Fatalf("missing tool %s", name)
	return nil
}

func decodeSchema(t *testing.T, tool *mcpsdk.Tool) map[string]any {
	t.Helper()
	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	return schema
}

func schemaProps(t *testing.T, schema map[string]any) map[string]any {
	t.Helper()
	props, _ := schema["properties"].(map[string]any)
	if props == nil {
		t.Fatalf("no properties in %#v", schema)
	}
	return props
}

func requiredSet(schema map[string]any) map[string]bool {
	out := map[string]bool{}
	values, _ := schema["required"].([]any)
	for _, value := range values {
		name, _ := value.(string)
		out[name] = true
	}
	return out
}

func callToolText(t *testing.T, cs *mcpsdk.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s protocol error: %v", name, err)
	}
	if res == nil || len(res.Content) == 0 {
		return ""
	}
	var b strings.Builder
	for _, content := range res.Content {
		if text, ok := content.(*mcpsdk.TextContent); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

func argsForVideoKey(schema map[string]any, key, id string) map[string]any {
	props, _ := schema["properties"].(map[string]any)
	args := fillRequired(schema, props)
	delete(args, "id")
	delete(args, "video_id")
	args[key] = id
	return args
}

func fillRequired(schema map[string]any, props map[string]any) map[string]any {
	out := map[string]any{}
	values, _ := schema["required"].([]any)
	for _, value := range values {
		name, _ := value.(string)
		if name == "" {
			continue
		}
		prop, _ := props[name].(map[string]any)
		out[name] = dummyJSON(prop)
	}
	return out
}

func dummyJSON(schema map[string]any) any {
	if schema == nil {
		return "x"
	}
	if value, ok := schema["const"]; ok {
		return value
	}
	if enum, ok := schema["enum"].([]any); ok && len(enum) > 0 {
		return enum[0]
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		if branches, ok := schema[key].([]any); ok && len(branches) > 0 {
			if branch, ok := branches[0].(map[string]any); ok {
				return dummyJSON(branch)
			}
		}
	}
	if props, ok := schema["properties"].(map[string]any); ok && schema["type"] == nil {
		return fillRequired(schema, props)
	}
	switch typed := schema["type"].(type) {
	case string:
		return dummyByType(typed, schema)
	case []any:
		for _, item := range typed {
			name, _ := item.(string)
			if name != "" && name != "null" {
				return dummyByType(name, schema)
			}
		}
	}
	return "x"
}

func dummyByType(typ string, schema map[string]any) any {
	switch typ {
	case "string":
		if schema["format"] == "date-time" {
			return "2020-01-02T03:04:05Z"
		}
		if schema["format"] == "date" {
			return "2020-01-02"
		}
		if n, ok := schema["minLength"].(float64); ok && n > 1 {
			return strings.Repeat("x", int(n))
		}
		return "x"
	case "integer":
		if n, ok := schema["minimum"].(float64); ok {
			return int(n)
		}
		return 1
	case "number":
		if n, ok := schema["minimum"].(float64); ok {
			return n
		}
		return 1.0
	case "boolean":
		return false
	case "array":
		n := 0
		if minItems, ok := schema["minItems"].(float64); ok {
			n = int(minItems)
		}
		itemSchema, _ := schema["items"].(map[string]any)
		items := make([]any, 0, n)
		for i := 0; i < n; i++ {
			items = append(items, dummyJSON(itemSchema))
		}
		return items
	case "object":
		props, _ := schema["properties"].(map[string]any)
		return fillRequired(schema, props)
	default:
		return "x"
	}
}
