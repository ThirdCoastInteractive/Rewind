//go:build thumbnail_calltool

package mcp

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/poster"
)

const thumbnailMCPTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func TestThumbnailToolsCallToolEndToEnd(t *testing.T) {
	runThumbnailToolsCallTool(t, false)
}

func TestThumbnailTextAddCallToolPortraitDefaults(t *testing.T) {
	runThumbnailToolsCallTool(t, true)
}

func runThumbnailToolsCallTool(t *testing.T, onlyPortraitTextAdd bool) {
	t.Setenv("SESSION_SECRET", "thumbnail-calltool-integration-secret")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	adminCfg, err := pgxpool.ParseConfig(thumbnailMCPTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	if err != nil {
		t.Fatalf("disposable integration DB: %v", err)
	}
	schema := "thumbmcp_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, `CREATE SCHEMA "`+schema+`"`); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(thumbnailMCPTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	var ext string
	if err = admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname),','),'') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&ext); err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + "," + strings.Trim(ext, ",") + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	goose.SetTableName(schema + ".goose_db_version")
	dbc := &db.DatabaseConnection{Pool: pool}
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	if err != nil {
		pool.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), `DROP SCHEMA "`+schema+`" CASCADE`)
		admin.Close()
	})
	user, project := uuid.New(), uuid.New()
	if _, err = pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, user, user.String(), user.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	document, err := json.Marshal(map[string]any{"version": 1, "title": "MCP thumbnail", "fps": 30, "width": 1920, "height": 1080, "segments": []any{}, "captions": []any{}, "overlays": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,segments,global_filters,editor_enabled,document) VALUES($1,$2,'MCP thumbnail','[]','[]',true,$3)`, project, user, document); err != nil {
		t.Fatal(err)
	}

	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerThumbnailTools(srv, dbc, t.TempDir())
	registerYouTubePublishTool(srv, dbc)
	registerMakeThumbnailTools(srv, dbc)
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(c context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			return next(withToken(c, &db.APIToken{ID: pgtype.UUID{Bytes: user, Valid: true}, UserID: pgtype.UUID{Bytes: user, Valid: true}, Name: "thumbnail test", Scopes: []string{"mcp:read", "mcp:write"}}), method, req)
		}
	})
	a, b := mcpsdk.NewInMemoryTransports()
	serverSession, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
	clientSession, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientSession.Close()
	call := func(name string, args map[string]any, out any) *mcpsdk.CallToolResult {
		t.Helper()
		res, e := clientSession.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
		if e != nil {
			t.Fatalf("%s: %v", name, e)
		}
		if res.IsError {
			var detail string
			if len(res.Content) > 0 {
				if text, ok := res.Content[0].(*mcpsdk.TextContent); ok {
					detail = text.Text
				}
			}
			t.Fatalf("%s returned error: %s", name, detail)
		}
		if len(res.Content) == 0 {
			t.Fatalf("%s returned no content", name)
		}
		text, ok := res.Content[0].(*mcpsdk.TextContent)
		if !ok {
			t.Fatalf("%s result content is %T", name, res.Content[0])
		}
		if out != nil {
			if e = json.Unmarshal([]byte(text.Text), out); e != nil {
				t.Fatalf("decode %s: %v (%s)", name, e, text.Text)
			}
		}
		return res
	}
	var created struct {
		ThumbnailID string `json:"thumbnail_id"`
		Rev         int    `json:"rev"`
	}
	call("create_thumbnail", map[string]any{"project_id": project.String(), "size": "yt", "layout": "split", "spec": map[string]any{"size": []int{1280, 720}, "layout": "split", "quality": 90, "layers": []any{}}}, &created)
	if created.ThumbnailID == "" || created.Rev != 1 {
		t.Fatalf("create result: %+v", created)
	}
	var got struct {
		ThumbnailID string `json:"thumbnail_id"`
		Rev         int    `json:"rev"`
		URL         string `json:"url"`
	}
	call("get_thumbnail", map[string]any{"thumbnail_id": created.ThumbnailID}, &got)
	if got.ThumbnailID != created.ThumbnailID || got.Rev != 1 {
		t.Fatalf("get result: %+v", got)
	}
	call("list_thumbnails", map[string]any{"project_id": project.String()}, nil)
	call("thumbnail_history", map[string]any{"thumbnail_id": created.ThumbnailID}, nil)
	call("save_thumb_style", map[string]any{"project_id": project.String(), "key": "calltool-style", "body": map[string]any{"fill": "#ffffff"}}, nil)
	var changed struct {
		Rev int `json:"rev"`
	}
	call("set_thumbnail_style", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 1, "style": "kino"}, &changed)
	if changed.Rev != 2 {
		t.Fatalf("style revision: %+v", changed)
	}
	var undone struct {
		Rev int `json:"rev"`
	}
	call("undo_thumbnail", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 2}, &undone)
	if undone.Rev != 3 {
		t.Fatalf("undo revision: %+v", undone)
	}
	call("redo_thumbnail", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 3}, nil)
	// A stale edit is returned as a structured revision conflict, not an opaque tool failure.
	conflict, err := clientSession.CallTool(ctx, &mcpsdk.CallToolParams{Name: "set_thumbnail_style", Arguments: map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 1, "style": "kino"}})
	if err != nil {
		t.Fatal(err)
	}
	structured, ok := conflict.StructuredContent.(map[string]any)
	if !ok || structured["code"] != "revision_conflict" {
		t.Fatalf("expected structured revision conflict, got %+v", conflict)
	}
	// Exercise the stateful text and geometry operations through the public wire tool schema.
	var layer struct {
		Rev   int `json:"rev"`
		Index int `json:"index"`
	}
	call("add_thumbnail_layer", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 4, "layer": map[string]any{"type": "text", "xy": []float64{80, 420}, "words": [][]string{{"HELLO", "fill"}}, "size": 96.0}}, &layer)
	if layer.Rev != 5 || layer.Index != 0 {
		t.Fatalf("add layer result: %+v", layer)
	}
	var moved struct {
		Rev int       `json:"rev"`
		Box []float64 `json:"box"`
	}
	call("move_thumbnail_layer", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 5, "index": 0, "xy": []float64{100, 400}}, &moved)
	if moved.Rev != 6 {
		t.Fatalf("move result: %+v", moved)
	}
	var fitted struct {
		Rev    int     `json:"rev"`
		Fitted float64 `json:"fitted_size"`
	}
	call("set_thumbnail_text", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 6, "index": 0, "words": [][]string{{"HELLO", "fill"}, {"WORLD", "fill2"}}, "size": 110.0, "maxw": 650.0}, &fitted)
	if fitted.Rev != 7 || fitted.Fitted <= 0 || fitted.Fitted > 110 {
		t.Fatalf("set text result: %+v", fitted)
	}
	call("add_thumbnail_layer", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 7, "layer": map[string]any{"type": "bar", "box": []float64{0, 0, 1280, 12}, "color": "#ffffff"}}, &layer)
	call("reorder_thumbnail_layer", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 8, "index": 1, "to": 0}, nil)
	// The frame-specific editor tools reject a text/bar layer instead of silently editing it.
	for _, item := range []struct {
		name string
		args map[string]any
	}{
		{"crop_thumbnail_layer", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 9, "index": 0, "crop": []float64{0, 0, 1920, 1080}}},
		{"set_thumbnail_frame", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 9, "index": 0, "video_id": uuid.NewString(), "t": 1.0}},
	} {
		res, e := clientSession.CallTool(ctx, &mcpsdk.CallToolParams{Name: item.name, Arguments: item.args})
		if e != nil || !res.IsError {
			t.Fatalf("%s should reject a non-frame layer (err=%v result=%+v)", item.name, e, res)
		}
	}
	call("delete_thumbnail_layer", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 9, "index": 0}, nil)
	call("set_thumbnail_layout", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 10, "layout": "split"}, nil)
	call("import_thumbnail_spec", map[string]any{"project_id": project.String(), "size": "yt", "layout": "split", "spec": map[string]any{"size": []int{1280, 720}, "layout": "split", "quality": 90, "layers": []any{}}}, nil)
	call("suggest_thumbnail_frames", map[string]any{"project_id": project.String(), "limit": 4}, nil)
	var retry struct {
		RetryRequestID string `json:"retry_request_id"`
	}
	call("request_retry", map[string]any{"target": map[string]any{"kind": "thumbnail", "id": created.ThumbnailID}, "note": "calltool test"}, &retry)
	if retry.RetryRequestID == "" {
		t.Fatal("retry request ID missing")
	}
	call("list_retry_requests", map[string]any{"project_id": project.String(), "author_bot": "me"}, nil)
	call("get_project_feedback", map[string]any{"project_id": project.String()}, nil)
	call("resolve_retry_request", map[string]any{"id": retry.RetryRequestID, "resolution": "declined", "comment": "test complete"}, nil)
	var short struct {
		ThumbnailID string `json:"thumbnail_id"`
	}
	call("create_thumbnail", map[string]any{"project_id": project.String(), "size": "short", "layout": "stack916", "spec": map[string]any{"size": []int{1080, 1920}, "layout": "stack916", "quality": 90, "layers": []any{}}}, &short)
	var shortLayer struct {
		Rev   int `json:"rev"`
		Index int `json:"index"`
		Layer struct {
			Type   string        `json:"type"`
			XY     []float64     `json:"xy"`
			Anchor string        `json:"anchor"`
			Size   float64       `json:"size"`
			MaxW   float64       `json:"maxw"`
			Words  []poster.Word `json:"words"`
		} `json:"layer"`
	}
	call("add_thumbnail_layer", map[string]any{"thumbnail_id": short.ThumbnailID, "rev": 1, "layer": map[string]any{"type": "text", "text": "Kino tonight"}}, &shortLayer)
	if shortLayer.Rev != 2 || shortLayer.Index != 0 || shortLayer.Layer.Type != "text" || len(shortLayer.Layer.XY) != 2 || shortLayer.Layer.XY[1] != 200 || shortLayer.Layer.Anchor != "center" || len(shortLayer.Layer.Words) != 1 {
		t.Fatalf("MCP short text add defaults: %+v", shortLayer)
	}
	safe := poster.CheckSafeZone(poster.Spec{Size: []int{1080, 1920}, Layers: []poster.Layer{{Type: "text", XY: shortLayer.Layer.XY, Anchor: shortLayer.Layer.Anchor, Size: shortLayer.Layer.Size, MaxW: shortLayer.Layer.MaxW, Words: shortLayer.Layer.Words}}}, nil)
	if !safe.OK {
		t.Fatalf("MCP short text defaults overflow safe zone: %+v", safe.Problems)
	}
	if onlyPortraitTextAdd {
		return
	}
	res, err := clientSession.CallTool(ctx, &mcpsdk.CallToolParams{Name: "repair_safe_zone", Arguments: map[string]any{"thumbnail_id": short.ThumbnailID, "rev": 1}})
	if err != nil || !res.IsError {
		t.Fatalf("repair_safe_zone without face model should report unavailable (err=%v result=%+v)", err, res)
	}
	// The compatibility tool is dry-run only here: this empty project must not enqueue or persist output.
	res, err = clientSession.CallTool(ctx, &mcpsdk.CallToolParams{Name: "make_thumbnail", Arguments: map[string]any{"project_id": project.String(), "frames": []any{}, "dry_run": true}})
	if err != nil || !res.IsError {
		t.Fatalf("make_thumbnail must reject missing frames (err=%v result=%+v)", err, res)
	}
	var rendered struct {
		AssetID string `json:"asset_id"`
		Rev     int    `json:"rev"`
		Width   int    `json:"width"`
		Height  int    `json:"height"`
		URL     string `json:"url"`
	}
	call("render_thumbnail", map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 11}, &rendered)
	if rendered.AssetID == "" || rendered.Width != 1280 || rendered.Height != 720 || rendered.URL == "" {
		t.Fatalf("render result: %+v", rendered)
	}
	parsedURL, err := url.Parse(rendered.URL)
	if err != nil || !ValidThumbnailAssetSignature(created.ThumbnailID, rendered.AssetID, parsedURL.Query().Get("exp"), parsedURL.Query().Get("sig"), time.Now()) {
		t.Fatalf("render URL signature invalid: %q (%v)", rendered.URL, err)
	}
	jobID := uuid.New()
	outputPath := filepath.Join(t.TempDir(), "ready.mp4")
	if err = os.WriteFile(outputPath, []byte("fixture render"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,file_path) VALUES($1,$2,$3,'MCP render','ready',$4)`, jobID, user, project, outputPath); err != nil {
		t.Fatal(err)
	}
	// With no project selection the publisher must keep the thumbnail optional
	// and return the configured-offline result without contacting YouTube.
	t.Setenv("YOUTUBE_REFRESH_TOKEN", "")
	var publish struct {
		Error     string `json:"error"`
		Published bool   `json:"published"`
		Metadata  struct {
			ThumbnailPath string `json:"thumbnail_path"`
		} `json:"metadata"`
	}
	call("publish_stitch_youtube", map[string]any{"project_id": project.String(), "job_id": jobID.String()}, &publish)
	if publish.Error != "youtube_not_configured" || publish.Published || publish.Metadata.ThumbnailPath != "" {
		t.Fatalf("no-selection publish result: %+v", publish)
	}
	var selected struct {
		ProjectID   string `json:"project_id"`
		ThumbnailID string `json:"thumbnail_id"`
	}
	call("set_project_thumbnail", map[string]any{"project_id": project.String(), "thumbnail_id": created.ThumbnailID, "rev": 11}, &selected)
	if selected.ThumbnailID != created.ThumbnailID {
		t.Fatalf("selection result: %+v", selected)
	}
	publish = struct {
		Error     string `json:"error"`
		Published bool   `json:"published"`
		Metadata  struct {
			ThumbnailPath string `json:"thumbnail_path"`
		} `json:"metadata"`
	}{}
	call("publish_stitch_youtube", map[string]any{"project_id": project.String(), "job_id": jobID.String()}, &publish)
	if publish.Error != "youtube_not_configured" || publish.Published || publish.Metadata.ThumbnailPath == "" {
		t.Fatalf("selected-thumbnail fallback publish result: %+v", publish)
	}
	var jobs int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 1 {
		t.Fatalf("thumbnail tools enqueued exports; stitch job count=%d", jobs)
	}
	readOnlyServer := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind-read-only", Version: "test"}, nil)
	registerThumbnailTools(readOnlyServer, dbc, t.TempDir())
	readOnlyServer.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(c context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			return next(withToken(c, &db.APIToken{ID: pgtype.UUID{Bytes: user, Valid: true}, UserID: pgtype.UUID{Bytes: user, Valid: true}, Name: "read-only", Scopes: []string{"mcp:read"}}), method, req)
		}
	})
	ra, rb := mcpsdk.NewInMemoryTransports()
	rs, err := readOnlyServer.Connect(ctx, ra, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	rc := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "read-only-test", Version: "1"}, nil)
	rcs, err := rc.Connect(ctx, rb, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rcs.Close()
	denied, err := rcs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "set_thumbnail_style", Arguments: map[string]any{"thumbnail_id": created.ThumbnailID, "rev": 4, "style": "kino"}})
	if err != nil || !denied.IsError {
		t.Fatalf("read-only token performed a write (err=%v result=%+v)", err, denied)
	}
}
