//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/internal/db"
)

func TestExportsQueueHTTPAdapterPriorityAndMixedAuthorization(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := stitchRenderDedupeDB(t, ctx)
	foreign := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, foreign, foreign.String(), foreign.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	// OSS project exports can be shared. A foreign job without a shared
	// project must still reject a mixed batch atomically.
	frameID, ownID, foreignID := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	for _, row := range []struct {
		id, owner, project pgtype.UUID
		title, kind        string
	}{{frameID, owner, project, "frame target", "frame"}, {ownID, owner, project, "owned export", "export"}, {foreignID, foreign, pgtype.UUID{}, "foreign export", "export"}} {
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,$4,'queued',100,$5,'[]','[]','{}')`, row.id, row.owner, row.project, row.title, row.kind); err != nil {
			t.Fatal(err)
		}
	}
	e, _, cookie := exportsHTTPApp(t, dbc, owner)
	request := func(path string, body any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(b)))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	response := request("/exports/priority", map[string]any{"exportsSelected": []string{frameID.String()}, "exportsPriority": "high", "exportsActionKind": "priority"})
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Priority updated") {
		t.Fatalf("frame priority response=%d %s", response.Code, response.Body.String())
	}
	var priority int
	if err := dbc.QueryRow(ctx, `SELECT priority FROM stitch_jobs WHERE id=$1`, frameID).Scan(&priority); err != nil {
		t.Fatal(err)
	}
	if priority == 100 {
		t.Fatalf("frame priority stayed at default: %s", frameID)
	}
	response = request("/exports/priority", map[string]any{"exportsSelected": []string{ownID.String(), foreignID.String()}, "exportsPriority": "high", "exportsActionKind": "priority"})
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "not allowed") {
		t.Fatalf("mixed authorization response=%d %s", response.Code, response.Body.String())
	}
	if err := dbc.QueryRow(ctx, `SELECT priority FROM stitch_jobs WHERE id=$1`, ownID).Scan(&priority); err != nil {
		t.Fatal(err)
	}
	if priority != 100 {
		t.Fatalf("authorized row changed in forbidden mixed batch: priority=%d", priority)
	}
}

func TestExportsQueueHTTPAdapterLogPosterAndStreamLoadedWindow(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := stitchRenderDedupeDB(t, ctx)
	ids := []pgtype.UUID{{Bytes: uuid.New(), Valid: true}, {Bytes: uuid.New(), Valid: true}, {Bytes: uuid.New(), Valid: true}}
	for i, id := range ids {
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,render_kind,segments,global_filters,document_snapshot,created_at,log_tail) VALUES($1,$2,$3,$4,'queued',100,'export','[]','[]','{}',$5,'adapter fixture log')`, id, owner, project, fmt.Sprintf("loaded-window-%d", i), time.Now().Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	e, sm, cookie := exportsHTTPApp(t, dbc, owner)
	jobPath := "/exports/job/" + ids[0].String() + "/log"
	logReq := httptest.NewRequest(http.MethodGet, jobPath, nil)
	logReq.AddCookie(cookie)
	logRec := httptest.NewRecorder()
	e.ServeHTTP(logRec, logReq)
	if logRec.Code != http.StatusOK || !strings.Contains(logRec.Body.String(), "adapter fixture log") {
		t.Fatalf("log response=%d %q", logRec.Code, logRec.Body.String())
	}

	t.Setenv("EXPORTS_DIR", t.TempDir())
	posterDir := filepath.Join(os.Getenv("EXPORTS_DIR"), "stitch")
	if err := os.MkdirAll(posterDir, 0o755); err != nil {
		t.Fatal(err)
	}
	posterPath := filepath.Join(posterDir, ids[0].String()+".poster.png")
	if err := os.WriteFile(posterPath, []byte("poster fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE stitch_jobs SET poster_path=$2 WHERE id=$1`, ids[0], posterPath); err != nil {
		t.Fatal(err)
	}
	e.GET("/api/stitch/:id/poster", content.HandleExportsPoster(sm, dbc))
	posterReq := httptest.NewRequest(http.MethodGet, "/api/stitch/"+ids[0].String()+"/poster", nil)
	posterReq.AddCookie(cookie)
	posterRec := httptest.NewRecorder()
	e.ServeHTTP(posterRec, posterReq)
	if posterRec.Code != http.StatusOK || posterRec.Body.String() != "poster fixture" {
		t.Fatalf("poster response=%d %q", posterRec.Code, posterRec.Body.String())
	}

	// A title change is not a progress bar or a counter. The live tick must
	// leave the row mounted, so the new title stays out of the stream.
	state := map[string]any{"exportsLoadedQueued": 2, "exportsRenderedState": map[string]string{ids[0].String(): "old-a", ids[1].String(): "old-b"}, "exportsRenderedStatuses": map[string]string{ids[0].String(): "queued", ids[1].String(): "queued"}, "exportsRenderedOrder": map[string][]string{"processing": {}, "queued": {ids[0].String(), ids[1].String()}, "ready": {}, "error": {}, "cancelled": {}}}
	stateJSON, _ := json.Marshal(state)
	streamCtx, cancel := context.WithCancel(context.Background())
	streamURL := "/exports/stream?lane=exports&status=all&datastar=" + url.QueryEscape(string(stateJSON))
	streamReq := httptest.NewRequest(http.MethodGet, streamURL, nil).WithContext(streamCtx)
	streamReq.AddCookie(cookie)
	streamRec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { e.ServeHTTP(streamRec, streamReq); close(done) }()
	time.Sleep(150 * time.Millisecond)
	if _, err := dbc.Exec(ctx, `UPDATE stitch_jobs SET title='loaded row updated by adapter' WHERE id=$1`, ids[0]); err != nil {
		cancel()
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(1800 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("SSE handler did not stop after request cancellation")
	}
	streamBody := streamRec.Body.String()
	if strings.Contains(streamBody, "loaded row updated by adapter") || strings.Contains(streamBody, "loaded-window-2") {
		t.Fatalf("SSE rewrote a job row: %s", streamBody)
	}
	if strings.Contains(streamBody, "data: selector #exports-queued\n") || strings.Contains(streamBody, "data: selector #exports-processing\n") {
		t.Fatalf("SSE rewrote a queue section: %s", streamBody)
	}
}

func exportsHTTPApp(t *testing.T, dbc *db.DatabaseConnection, owner pgtype.UUID) (*echo.Echo, *auth.SessionManager, *http.Cookie) {
	t.Helper()
	sm := auth.NewSessionManager("exports-http-integration-test-session-key")
	sessionResponse := httptest.NewRecorder()
	if err := sm.SaveSession(sessionResponse, httptest.NewRequest(http.MethodGet, "/", nil), owner.String(), "fixture", auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	cookies := sessionResponse.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("session cookie was not created")
	}
	e := echo.New()
	handler := content.HandleExportsQueue(sm, dbc)
	e.GET("/exports", handler)
	e.GET("/exports/list", handler)
	e.GET("/exports/stream", handler)
	e.GET("/exports/job/:id", handler)
	e.GET("/exports/job/:id/log", handler)
	for _, action := range []string{"reorder", "priority", "cancel", "retry", "worker", "undo"} {
		e.POST("/exports/"+action, handler)
	}
	return e, sm, cookies[0]
}
