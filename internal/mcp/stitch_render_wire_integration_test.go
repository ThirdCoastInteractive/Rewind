//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

const stitchRenderWireTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func TestCheckTeaserNextCallsRenderThroughMCP(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project, _ := stitchRenderWireTestDB(t, ctx)
	doc := stitch.Document{Version: stitch.CurrentVersion, Title: "Wire fixture", FPS: 24, Width: 160, Height: 90, Segments: []stitch.Segment{{ID: "black", Type: "gap", StartUS: 0, DurationUS: 20_000_000}}}
	docJSON, _ := json.Marshal(doc)
	if _, err := dbc.Exec(ctx, `UPDATE stitch_projects SET title=$1,document=$2,document_version=$3,revision=0,editor_enabled=true WHERE id=$4`, doc.Title, docJSON, stitch.CurrentVersion, project); err != nil {
		t.Fatal(err)
	}
	var err error
	if _, err = stitch.NewStore(dbc).Enable(ctx, owner, project); err != nil {
		t.Fatal(err)
	}

	tok := &db.APIToken{UserID: owner, Scopes: []string{"mcp:read", "mcp:write"}}
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(c context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			return next(withToken(c, tok), method, req)
		}
	})
	registerStitchEditorRenderTools(srv, dbc)
	registerTeaserTools(srv, dbc)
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
	checked, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "check_teaser", Arguments: map[string]any{"project_id": project.String()}})
	if err != nil || checked.IsError {
		t.Fatalf("check_teaser: err=%v result=%+v", err, checked)
	}
	var report map[string]any
	if err = json.Unmarshal([]byte(checked.Content[0].(*mcpsdk.TextContent).Text), &report); err != nil {
		t.Fatal(err)
	}
	calls, ok := report["next_calls"].([]any)
	if !ok || len(calls) != 2 {
		t.Fatalf("next_calls=%#v", report["next_calls"])
	}
	rendered := map[string]bool{}
	for _, raw := range calls {
		call := raw.(map[string]any)
		name := call["tool"].(string)
		args := call["arguments"].(map[string]any)
		result, callErr := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
		if callErr != nil || result.IsError {
			message := ""
			if result != nil && len(result.Content) > 0 {
				if text, ok := result.Content[0].(*mcpsdk.TextContent); ok {
					message = text.Text
				}
			}
			t.Fatalf("next_call %s failed: err=%v result=%+v content=%s", name, callErr, result, message)
		}
		rendered[name] = true
		if name == "stitch_preview" {
			assertTeaserProxy(t, result, project.String(), 2_000_000, 4_000_000)
		}
		if name == "stitch_frame" {
			if len(result.Content) != 2 {
				t.Fatalf("direct frame content count=%d", len(result.Content))
			}
			if image, ok := result.Content[1].(*mcpsdk.ImageContent); !ok || image.MIMEType != "image/png" || !strings.HasPrefix(string(image.Data), "\x89PNG\r\n\x1a\n") {
				t.Fatalf("direct frame image content: %#v", result.Content[1])
			}
			var frame map[string]any
			if err = json.Unmarshal([]byte(result.Content[0].(*mcpsdk.TextContent).Text), &frame); err != nil {
				t.Fatal(err)
			}
			options, ok := frame["options"].(map[string]any)
			if frame["kind"] != "frame" || frame["status"] != "ready" || !ok || options["format"] != "png" {
				t.Fatalf("frame next_call result: %#v", frame)
			}
			if _, exists := frame["job_id"]; exists {
				t.Fatalf("direct frame unexpectedly returned a job id: %#v", frame)
			}
		}
	}
	if !rendered["stitch_preview"] || !rendered["stitch_frame"] {
		t.Fatalf("check_teaser omitted required renders: %#v", rendered)
	}
	legacyFrame, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "stitch_frame", Arguments: map[string]any{"project_id": project.String(), "revision": 0, "operation_key": "legacy-frame-format", "frame_time_us": 10_000_000, "format": "mp4"}})
	if err != nil || legacyFrame.IsError {
		t.Fatalf("legacy frame format: err=%v result=%+v", err, legacyFrame)
	}
	var legacyFrameResult map[string]any
	if err = json.Unmarshal([]byte(legacyFrame.Content[0].(*mcpsdk.TextContent).Text), &legacyFrameResult); err != nil {
		t.Fatal(err)
	}
	warning, _ := legacyFrameResult["warning"].(string)
	if !strings.Contains(warning, "always PNG") {
		t.Fatalf("legacy frame format had no warning: %#v", legacyFrameResult)
	}

	// Required-only preview arguments must be accepted by MCP schema validation
	// and receive the same documented defaults as the suggested call.
	minimal, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "stitch_preview", Arguments: map[string]any{"project_id": project.String(), "revision": 0, "start_us": 0, "end_us": 3_000_000}})
	if err != nil || minimal.IsError {
		t.Fatalf("minimal preview: err=%v result=%+v", err, minimal)
	}
	assertTeaserProxy(t, minimal, project.String(), 1_500_000, 3_000_000)
	uncensored, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "stitch_preview", Arguments: map[string]any{"project_id": project.String(), "revision": 0, "start_us": 0, "end_us": 3_000_000, "censor": map[string]any{"enabled": false}}})
	if err != nil || uncensored.IsError {
		t.Fatalf("uncensored preview: err=%v result=%+v", err, uncensored)
	}
	assertTeaserProxy(t, uncensored, project.String(), 1_500_000, 3_000_000)
	oversized, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "stitch_preview", Arguments: map[string]any{"project_id": project.String(), "revision": 0, "start_us": 0, "end_us": 5_000_000}})
	if err != nil || !oversized.IsError {
		t.Fatalf("preview accepted a range beyond four seconds: err=%v result=%+v", err, oversized)
	}
	var jobs int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("direct renders wrote jobs: count=%d err=%v", jobs, err)
	}
}

func assertTeaserProxy(t *testing.T, result *mcpsdk.CallToolResult, project string, frameTime, duration int64) {
	t.Helper()
	if len(result.Content) != 2 {
		t.Fatalf("direct proxy content count=%d", len(result.Content))
	}
	text, ok := result.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("direct proxy metadata: %T", result.Content[0])
	}
	var metadata struct {
		ProjectID string `json:"project_id"`
		Kind      string `json:"kind"`
		MIME      string `json:"mime"`
		FrameTime int64  `json:"frame_time_us"`
		Duration  int64  `json:"duration_us"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Size      int    `json:"size_bytes"`
	}
	if err := json.Unmarshal([]byte(text.Text), &metadata); err != nil {
		t.Fatal(err)
	}
	if metadata.ProjectID != project || metadata.Kind != "proxy" || metadata.MIME != "video/mp4" ||
		metadata.FrameTime != frameTime || metadata.Duration != duration || metadata.Width != 640 || metadata.Height != 360 {
		t.Fatalf("direct proxy metadata: %+v", metadata)
	}
	resource, ok := result.Content[1].(*mcpsdk.EmbeddedResource)
	if !ok || resource.Resource == nil || resource.Resource.MIMEType != "video/mp4" ||
		len(resource.Resource.Blob) != metadata.Size || metadata.Size < 8 || string(resource.Resource.Blob[4:8]) != "ftyp" {
		t.Fatalf("direct proxy returned invalid MP4 resource (declared size %d)", metadata.Size)
	}
}

func stitchRenderWireTestDB(t *testing.T, ctx context.Context) (*db.DatabaseConnection, pgtype.UUID, pgtype.UUID, pgtype.UUID) {
	t.Helper()
	adminConfig, err := pgxpool.ParseConfig(stitchRenderWireTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminConfig)
	if err != nil {
		t.Fatal(err)
	}
	schema := "mcp_render_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, `CREATE SCHEMA `+wireSQLIdent(schema)); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(stitchRenderWireTestDSN)
	if err != nil {
		admin.Close()
		t.Fatal(err)
	}
	var extensionSchemas string
	if err = admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname), ','), '') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&extensionSchemas); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema + "," + strings.Trim(extensionSchemas, ",") + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		admin.Close()
		t.Fatal(err)
	}
	goose.SetTableName(schema + ".goose_db_version")
	dbc := &db.DatabaseConnection{Pool: pool}
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	if err != nil {
		pool.Close()
		_, _ = admin.Exec(ctx, `DROP SCHEMA `+wireSQLIdent(schema)+` CASCADE`)
		admin.Close()
		t.Fatal(err)
	}
	owner, project, video := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", owner, owner.String(), owner.String()+"@test"); err != nil {
		pool.Close()
		_, _ = admin.Exec(ctx, `DROP SCHEMA `+wireSQLIdent(schema)+` CASCADE`)
		admin.Close()
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'Wire fixture','[]','[]')", project, owner); err != nil {
		pool.Close()
		_, _ = admin.Exec(ctx, `DROP SCHEMA `+wireSQLIdent(schema)+` CASCADE`)
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), `DROP SCHEMA `+wireSQLIdent(schema)+` CASCADE`)
		admin.Close()
	})
	return dbc, owner, project, video
}

func wireSQLIdent(value string) string { return `"` + strings.ReplaceAll(value, `"`, `""`) + `"` }
