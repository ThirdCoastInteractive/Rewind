//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/mcp"
)

func TestMCPAndHTTPExportQueueStateParity(t *testing.T) {
	ctx := context.Background()
	mcpDB, _, _ := stitchRenderDedupeDB(t, ctx)
	httpDB, _, _ := stitchRenderDedupeDB(t, ctx)
	// The HTTP and MCP fixtures use different databases, but identical stable IDs.
	owner, project := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	ids := map[string]uuid.UUID{}
	for _, name := range []string{"move", "peer", "retry", "cancel"} {
		ids[name] = uuid.New()
	}
	seed := func(dbc *db.DatabaseConnection) {
		if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled,role) VALUES($1,'queue-admin',$2,'fixture',true,'admin')`, owner, owner.String()+"@parity.test"); err != nil {
			t.Fatal(err)
		}
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'parity','[]','[]')`, project, owner); err != nil {
			t.Fatal(err)
		}
		for _, row := range []struct{ name, status string }{{"move", "queued"}, {"peer", "queued"}, {"retry", "error"}, {"cancel", "queued"}} {
			if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,$4,$5,100,'export','[]','[]','{}')`, ids[row.name], owner, project, row.name, row.status); err != nil {
				t.Fatal(err)
			}
		}
	}
	seed(mcpDB)
	seed(httpDB)
	session, err := mcp.LocalSession(ctx, mcpDB, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	sm := auth.NewSessionManager("exports-queue-parity-integration-session-key")
	sessionResponse := httptest.NewRecorder()
	if err := sm.SaveSession(sessionResponse, httptest.NewRequest(http.MethodGet, "/", nil), owner.String(), "queue-admin", auth.AccessAdmin); err != nil {
		t.Fatal(err)
	}
	cookie := sessionResponse.Result().Cookies()[0]
	e := echo.New()
	handler := content.HandleExportsQueue(sm, httpDB)
	for _, route := range []string{"reorder", "priority", "cancel", "retry", "worker"} {
		e.POST("/exports/"+route, handler)
	}
	httpCall := func(path string, args map[string]any) {
		t.Helper()
		b, _ := json.Marshal(args)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(b)))
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "Unable to apply export queue action") {
			t.Fatalf("HTTP %s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	mcpCall := func(name string, args map[string]any) {
		t.Helper()
		res, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
		if err != nil || res == nil || res.IsError {
			t.Fatalf("MCP %s failed: %#v %v", name, res, err)
		}
	}
	check := func(label string) {
		t.Helper()
		for _, id := range ids {
			var left, right struct {
				Status             string
				Attempts, Priority int
				QueuePos           *float64
			}
			for _, x := range []struct {
				d   *db.DatabaseConnection
				out *struct {
					Status             string
					Attempts, Priority int
					QueuePos           *float64
				}
			}{{mcpDB, &left}, {httpDB, &right}} {
				if err := x.d.QueryRow(ctx, `SELECT status::text,attempts,priority,queue_pos FROM stitch_jobs WHERE id=$1`, id).Scan(&x.out.Status, &x.out.Attempts, &x.out.Priority, &x.out.QueuePos); err != nil {
					t.Fatal(err)
				}
			}
			if !reflect.DeepEqual(left, right) {
				t.Fatalf("%s mismatch for %s: MCP=%+v HTTP=%+v", label, id, left, right)
			}
		}
		var p1, p2 bool
		var c1, c2 int
		if err := mcpDB.QueryRow(ctx, `SELECT paused,concurrency FROM export_queue_control WHERE id=true`).Scan(&p1, &c1); err != nil {
			t.Fatal(err)
		}
		if err := httpDB.QueryRow(ctx, `SELECT paused,concurrency FROM export_queue_control WHERE id=true`).Scan(&p2, &c2); err != nil {
			t.Fatal(err)
		}
		if p1 != p2 || c1 != c2 {
			t.Fatalf("%s worker state differs: (%v,%d) (%v,%d)", label, p1, c1, p2, c2)
		}
	}
	mcpCall("set_stitch_export_priority", map[string]any{"ids": []string{ids["move"].String()}, "tier": "high"})
	httpCall("/exports/priority", map[string]any{"exportsSelected": []string{ids["move"].String()}, "exportsPriority": "high", "exportsActionKind": "priority"})
	check("priority")
	mcpCall("move_stitch_export", map[string]any{"id": ids["move"].String(), "to_top": true})
	httpCall("/exports/reorder", map[string]any{"exportsActionID": ids["move"].String(), "exportsSelected": []string{ids["move"].String()}, "exportsActionKind": "top"})
	check("move")
	mcpCall("retry_stitch_exports", map[string]any{"ids": []string{ids["retry"].String()}})
	httpCall("/exports/retry", map[string]any{"exportsSelected": []string{ids["retry"].String()}, "exportsActionKind": "retry"})
	check("retry")
	mcpCall("cancel_stitch_exports", map[string]any{"ids": []string{ids["cancel"].String()}})
	httpCall("/exports/cancel", map[string]any{"exportsSelected": []string{ids["cancel"].String()}, "exportsActionKind": "cancel"})
	check("cancel")
	mcpCall("pause_stitch_worker", map[string]any{})
	httpCall("/exports/worker", map[string]any{"exportsWorkerAction": "toggle", "exportsPaused": true})
	check("pause")
	mcpCall("resume_stitch_worker", map[string]any{})
	httpCall("/exports/worker", map[string]any{"exportsWorkerAction": "toggle", "exportsPaused": false})
	check("resume")
	mcpCall("set_stitch_concurrency", map[string]any{"step": 1})
	httpCall("/exports/worker", map[string]any{"exportsWorkerAction": "step", "step": 1})
	check("concurrency")
}
