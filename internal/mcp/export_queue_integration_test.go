//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const mcpExportQueueTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

type exportQueueIntegrationAuth struct{ workspaces map[string]string }

func (a *exportQueueIntegrationAuth) Current(*http.Request) (*plugin.Actor, error) {
	return nil, plugin.ErrNotSupported
}

func (a *exportQueueIntegrationAuth) Login(http.ResponseWriter, *http.Request) error {
	return plugin.ErrNotSupported
}
func (a *exportQueueIntegrationAuth) Logout(http.ResponseWriter, *http.Request) error {
	return plugin.ErrNotSupported
}
func (a *exportQueueIntegrationAuth) Register(http.ResponseWriter, *http.Request) error {
	return plugin.ErrNotSupported
}
func (a *exportQueueIntegrationAuth) LoginPath() string { return "/login" }
func (a *exportQueueIntegrationAuth) Mount(*echo.Echo)  {}
func (a *exportQueueIntegrationAuth) WorkspaceForUser(_ context.Context, user string) (string, error) {
	if workspace := a.workspaces[user]; workspace != "" {
		return workspace, nil
	}
	return "", fmt.Errorf("workspace unavailable")
}

type exportQueueIntegrationLive struct{}

func (exportQueueIntegrationLive) CreateInput(context.Context, *plugin.Actor, string) (*plugin.LiveInput, error) {
	return nil, plugin.ErrNotSupported
}
func (exportQueueIntegrationLive) GetInput(context.Context, *plugin.Actor, string) (*plugin.LiveInput, error) {
	return nil, plugin.ErrNotSupported
}
func (exportQueueIntegrationLive) ListInputs(context.Context, *plugin.Actor) ([]*plugin.LiveInput, error) {
	return nil, plugin.ErrNotSupported
}
func (exportQueueIntegrationLive) DeleteInput(context.Context, *plugin.Actor, string) error {
	return plugin.ErrNotSupported
}
func (exportQueueIntegrationLive) AddOutput(context.Context, *plugin.Actor, string, string, string) (*plugin.LiveOutput, error) {
	return nil, plugin.ErrNotSupported
}
func (exportQueueIntegrationLive) RemoveOutput(context.Context, *plugin.Actor, string, string) error {
	return plugin.ErrNotSupported
}
func (exportQueueIntegrationLive) EnableOutput(context.Context, *plugin.Actor, string, string, bool) error {
	return plugin.ErrNotSupported
}
func (exportQueueIntegrationLive) Mount(*echo.Echo) {}

func exportQueueIntegrationDB(t *testing.T, ctx context.Context) *db.DatabaseConnection {
	t.Helper()
	adminCfg, err := pgxpool.ParseConfig(mcpExportQueueTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	schema := "mcp_exportq_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA \""+schema+"\""); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(mcpExportQueueTestDSN)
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
		_, _ = admin.Exec(ctx, "DROP SCHEMA \""+schema+"\" CASCADE")
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA \""+schema+"\" CASCADE")
		admin.Close()
	})
	return dbc
}

func exportQueueCall(t *testing.T, dbc *db.DatabaseConnection, user pgtype.UUID, name string, args map[string]any) *mcpsdk.CallToolResult {
	t.Helper()
	ctx := context.Background()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerExportQueueTools(srv, dbc)
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			ctx = withToken(ctx, &db.APIToken{ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, UserID: user, Name: "integration-bot", Scopes: []string{"mcp:read", "mcp:write"}})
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
	result, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func exportQueueResultJSON(t *testing.T, result *mcpsdk.CallToolResult, out any) {
	t.Helper()
	if result == nil || result.IsError {
		t.Fatalf("MCP tool failed: %#v", result)
	}
	for _, content := range result.Content {
		if text, ok := content.(*mcpsdk.TextContent); ok {
			if err := json.Unmarshal([]byte(text.Text), out); err != nil {
				t.Fatalf("decode result %q: %v", text.Text, err)
			}
			return
		}
	}
	t.Fatalf("MCP tool returned no JSON content: %#v", result)
}

func TestMCPExportQueueAccessAndMutationParity(t *testing.T) {
	ctx := context.Background()
	dbc := exportQueueIntegrationDB(t, ctx)
	workspaceA, workspaceB := uuid.New(), uuid.New()
	owner, admin, foreign := uuid.New(), uuid.New(), uuid.New()
	auth := &exportQueueIntegrationAuth{workspaces: map[string]string{owner.String(): workspaceA.String(), admin.String(): workspaceA.String(), foreign.String(): workspaceB.String()}}
	plugin.Reset()
	plugin.Use(plugin.Set{Authn: auth, Live: exportQueueIntegrationLive{}})
	t.Cleanup(plugin.Reset)
	for _, u := range []struct {
		id   uuid.UUID
		role string
	}{{owner, "user"}, {admin, "admin"}, {foreign, "user"}} {
		if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled,role) VALUES($1,$2,$3,'fixture',true,$4)`, u.id, u.id.String(), u.id.String()+"@integration.test", u.role); err != nil {
			t.Fatal(err)
		}
	}
	projectA, projectB := uuid.New(), uuid.New()
	for _, p := range []struct{ id, creator uuid.UUID }{{projectA, owner}, {projectB, foreign}} {
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'Queue fixture','[]','[]')`, p.id, p.creator); err != nil {
			t.Fatal(err)
		}
	}
	ids := make([]uuid.UUID, 0, 260)
	for i := 0; i < 260; i++ {
		id := uuid.New()
		ids = append(ids, id)
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,$4,'queued',100,'export','[]','[]','{}')`, id, owner, projectA, fmt.Sprintf("job-%03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	foreignJob := uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,'foreign','queued','export','[]','[]','{}')`, foreignJob, foreign, projectB); err != nil {
		t.Fatal(err)
	}
	foreignPrivateJob := uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,title,status,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,'foreign private','queued','export','[]','[]','{}')`, foreignPrivateJob, foreign); err != nil {
		t.Fatal(err)
	}
	staleSourceJob, staleVideo := uuid.New(), uuid.New()
	staleDoc, err := json.Marshal(stitch.Document{Version: stitch.CurrentVersion, Title: "stale source", FPS: 24, Width: 320, Height: 180, Segments: []stitch.Segment{{ID: "stale-clip", Type: "video", VideoID: staleVideo.String(), StartUS: 0, SourceInUS: 0, DurationUS: 1_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	// A historical terminal job may still reference footage that has been removed.
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,'stale source','error','export','[]','[]',$4)`, staleSourceJob, owner, projectA, staleDoc); err != nil {
		t.Fatal(err)
	}
	var page struct {
		Jobs []struct {
			ID string `json:"id"`
		} `json:"jobs"`
		NextCursor string `json:"next_cursor"`
	}
	exportQueueResultJSON(t, exportQueueCall(t, dbc, pgtype.UUID{Bytes: owner, Valid: true}, "stitch_list_exports", map[string]any{"page_size": 200}), &page)
	if len(page.Jobs) != 200 || page.NextCursor == "" {
		t.Fatalf("first page=%d cursor=%q", len(page.Jobs), page.NextCursor)
	}
	var next struct {
		Jobs []struct {
			ID string `json:"id"`
		} `json:"jobs"`
	}
	exportQueueResultJSON(t, exportQueueCall(t, dbc, pgtype.UUID{Bytes: owner, Valid: true}, "stitch_list_exports", map[string]any{"page_size": 200, "cursor": page.NextCursor}), &next)
	if len(next.Jobs) != 60 {
		t.Fatalf("second page=%d, want 60 accessible remainder", len(next.Jobs))
	}
	logsDir := t.TempDir()
	t.Setenv("EXPORTS_DIR", logsDir)
	if err := os.MkdirAll(filepath.Join(logsDir, "stitch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logsDir, "stitch", ids[0].String()+".attempt-1.log"), []byte("first line\nsecond line\nthird line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var detail struct {
		LogTail []string `json:"log_tail"`
	}
	exportQueueResultJSON(t, exportQueueCall(t, dbc, pgtype.UUID{Bytes: owner, Valid: true}, "get_stitch_export", map[string]any{"id": ids[0].String(), "log_lines": 2}), &detail)
	if len(detail.LogTail) != 2 || detail.LogTail[0] != "second line" || detail.LogTail[1] != "third line" {
		t.Fatalf("MCP file-backed log fallback=%v", detail.LogTail)
	}
	var adminPage struct {
		Jobs []struct {
			ID string `json:"id"`
		} `json:"jobs"`
	}
	exportQueueResultJSON(t, exportQueueCall(t, dbc, pgtype.UUID{Bytes: admin, Valid: true}, "stitch_list_exports", map[string]any{"page_size": 200, "all_users": true}), &adminPage)
	if len(adminPage.Jobs) != 200 {
		t.Fatalf("admin same-workspace page=%d", len(adminPage.Jobs))
	}
	exportQueueResultJSON(t, exportQueueCall(t, dbc, pgtype.UUID{Bytes: admin, Valid: true}, "stitch_list_exports", map[string]any{"q": "foreign", "all_users": true}), &adminPage)
	if len(adminPage.Jobs) != 0 {
		t.Fatalf("admin bot listed foreign workspace jobs: %v", adminPage.Jobs)
	}
	foreignDetail := exportQueueCall(t, dbc, pgtype.UUID{Bytes: admin, Valid: true}, "get_stitch_export", map[string]any{"id": foreignJob.String()})
	if foreignDetail == nil || !foreignDetail.IsError {
		t.Fatalf("admin bot crossed workspace: %#v", foreignDetail)
	}
	foreignPrivateDetail := exportQueueCall(t, dbc, pgtype.UUID{Bytes: admin, Valid: true}, "get_stitch_export", map[string]any{"id": foreignPrivateJob.String()})
	if foreignPrivateDetail == nil || !foreignPrivateDetail.IsError {
		t.Fatalf("admin bot crossed workspace for projectless legacy job: %#v", foreignPrivateDetail)
	}
	for name, user := range map[string]uuid.UUID{"owner": owner, "admin bot": admin} {
		staleDetail := exportQueueCall(t, dbc, pgtype.UUID{Bytes: user, Valid: true}, "get_stitch_export", map[string]any{"id": staleSourceJob.String()})
		if staleDetail == nil || !staleDetail.IsError {
			t.Fatalf("%s read a stale private source snapshot: %#v", name, staleDetail)
		}
	}
	jobID := ids[0].String()
	var eventCount int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_job_events`).Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if result := exportQueueCall(t, dbc, pgtype.UUID{Bytes: owner, Valid: true}, "set_stitch_export_priority", map[string]any{"ids": []string{jobID}, "tier": "high", "dry_run": true}); result == nil || result.IsError {
		t.Fatalf("priority dry run: %#v", result)
	}
	var priority int
	if err := dbc.QueryRow(ctx, "SELECT priority FROM stitch_jobs WHERE id=$1", ids[0]).Scan(&priority); err != nil || priority != 100 {
		t.Fatalf("dry run changed priority=%d err=%v", priority, err)
	}
	if result := exportQueueCall(t, dbc, pgtype.UUID{Bytes: owner, Valid: true}, "cancel_stitch_exports", map[string]any{"ids": []string{jobID}, "dry_run": true}); result == nil || result.IsError {
		t.Fatalf("cancel dry run: %#v", result)
	}
	var status string
	if err := dbc.QueryRow(ctx, "SELECT status::text FROM stitch_jobs WHERE id=$1", ids[0]).Scan(&status); err != nil || status != "queued" {
		t.Fatalf("dry run changed status=%s err=%v", status, err)
	}
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_job_events`).Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if eventCount != 0 {
		t.Fatalf("dry-run mutations wrote %d events", eventCount)
	}
	var posBefore *float64
	if err := dbc.QueryRow(ctx, `SELECT queue_pos FROM stitch_jobs WHERE id=$1`, ids[0]).Scan(&posBefore); err != nil {
		t.Fatal(err)
	}
	moveDry := exportQueueCall(t, dbc, pgtype.UUID{Bytes: owner, Valid: true}, "move_stitch_export", map[string]any{"id": jobID, "to_top": true, "dry_run": true})
	if moveDry == nil || moveDry.IsError {
		t.Fatalf("move dry run: %#v", moveDry)
	}
	var posAfter *float64
	if err := dbc.QueryRow(ctx, `SELECT queue_pos FROM stitch_jobs WHERE id=$1`, ids[0]).Scan(&posAfter); err != nil {
		t.Fatal(err)
	}
	if posBefore == nil && posAfter != nil || posBefore != nil && (posAfter == nil || *posBefore != *posAfter) {
		t.Fatalf("move dry run changed queue_pos: %v -> %v", posBefore, posAfter)
	}
	if result := exportQueueCall(t, dbc, pgtype.UUID{Bytes: owner, Valid: true}, "move_stitch_export", map[string]any{"id": jobID, "to_top": true}); result == nil || result.IsError {
		t.Fatalf("move: %#v", result)
	}
	if result := exportQueueCall(t, dbc, pgtype.UUID{Bytes: owner, Valid: true}, "cancel_stitch_exports", map[string]any{"ids": []string{jobID}}); result == nil || result.IsError {
		t.Fatalf("cancel: %#v", result)
	}
	if err := dbc.QueryRow(ctx, "SELECT status::text FROM stitch_jobs WHERE id=$1", ids[0]).Scan(&status); err != nil || status != "cancelled" {
		t.Fatalf("cancel status=%s err=%v", status, err)
	}
	if result := exportQueueCall(t, dbc, pgtype.UUID{Bytes: owner, Valid: true}, "retry_stitch_exports", map[string]any{"ids": []string{jobID}}); result == nil || result.IsError {
		t.Fatalf("retry: %#v", result)
	}
	var attempts int
	if err := dbc.QueryRow(ctx, "SELECT status::text,attempts FROM stitch_jobs WHERE id=$1", ids[0]).Scan(&status, &attempts); err != nil || status != "queued" || attempts != 0 {
		t.Fatalf("retry status=%s attempts=%d err=%v", status, attempts, err)
	}
	if result := exportQueueCall(t, dbc, pgtype.UUID{Bytes: owner, Valid: true}, "pause_stitch_worker", map[string]any{"dry_run": true}); result == nil || !result.IsError {
		t.Fatalf("non-admin bot was allowed to pause worker: %#v", result)
	}
	if result := exportQueueCall(t, dbc, pgtype.UUID{Bytes: admin, Valid: true}, "pause_stitch_worker", map[string]any{"dry_run": true}); result == nil || result.IsError {
		t.Fatalf("admin bot worker dry run: %#v", result)
	}
	adminPriority := exportQueueCall(t, dbc, pgtype.UUID{Bytes: admin, Valid: true}, "set_stitch_export_priority", map[string]any{"ids": []string{ids[1].String()}, "tier": "high"})
	if adminPriority == nil || adminPriority.IsError {
		t.Fatalf("admin bot priority: %#v", adminPriority)
	}
	var author string
	if err := dbc.QueryRow(ctx, "SELECT author_kind FROM stitch_job_events WHERE job_id=$1 AND kind='priority' ORDER BY id DESC LIMIT 1", ids[1]).Scan(&author); err != nil || author != "bot" {
		t.Fatalf("admin bot author=%q err=%v", author, err)
	}
}

func TestMCPExportRetryCensorStatus(t *testing.T) {
	ctx := context.Background()
	dbc := exportQueueIntegrationDB(t, ctx)
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	project, id := uuid.New(), uuid.New()
	if _, err := dbc.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,'retry','retry@fixture.test','fixture',true)", owner); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'retry','[]','[]')", project, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, "INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,censor_result) VALUES($1,$2,$3,'retry','queued','export',$4)", id, owner, project, []byte(`{"status":"disabled","enabled":false}`)); err != nil {
		t.Fatal(err)
	}
	check := func(result censorResultView) {
		t.Helper()
		if result.Status != "pending" || result.Enabled != nil || result.WordsAligned != nil {
			t.Fatalf("stale attempt exposed: %+v", result)
		}
	}
	var detail stitchExportDetail
	exportQueueResultJSON(t, exportQueueCall(t, dbc, owner, "get_stitch_export", map[string]any{"id": id.String()}), &detail)
	if detail.CensorResult == nil {
		t.Fatal("queued detail missing censor status")
	}
	check(*detail.CensorResult)
	if _, err := dbc.Exec(ctx, "UPDATE stitch_jobs SET status='processing' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	var queue stitchExportQueueStatus
	exportQueueResultJSON(t, exportQueueCall(t, dbc, owner, "get_stitch_export_queue", map[string]any{}), &queue)
	check(queue.CensorResult[id.String()])
}
