//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchFrameSnapshotRejectsForeignAndStaleWithoutQueueing(t *testing.T) {
	dbc, owner, project := openStitchTest(t)
	ctx := context.Background()
	store := stitch.NewStore(dbc)
	initial, err := store.Enable(ctx, owner, project)
	if err != nil {
		t.Fatal(err)
	}
	options := stitch.RenderOptions{Quality: "high", CaptionMode: "none", FrameTimeUS: 0}

	foreign := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := store.FrameSnapshot(ctx, foreign, project, initial.Revision, options); !errors.Is(err, stitch.ErrNotFound) {
		t.Fatalf("foreign owner error=%v, want not found", err)
	}
	if _, err := store.FrameSnapshot(ctx, owner, project, initial.Revision+1, options); !errors.Is(err, stitch.ErrConflict) {
		t.Fatalf("stale revision error=%v, want conflict", err)
	}
	var jobs int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("direct frame request created %d render jobs", jobs)
	}
}

func TestStitchFrameHTTPSuccessReturnsPNGWithoutQueueing(t *testing.T) {
	dbc, owner, project := openStitchTest(t)
	ctx := context.Background()
	document := stitch.Document{
		Version: stitch.CurrentVersion, Title: "Direct frame fixture", FPS: 24, Width: 160, Height: 90,
		Segments: []stitch.Segment{{ID: "black", Type: "gap", StartUS: 0, DurationUS: 2_000_000}},
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE stitch_projects SET title=$1,document=$2,document_version=$3,revision=0,editor_enabled=true WHERE id=$4`, document.Title, encoded, stitch.CurrentVersion, project); err != nil {
		t.Fatal(err)
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is required for a direct frame render")
	}
	_ = ffmpeg // Renderer discovers ffmpeg through PATH; confirm it exists for this integration test.
	exportsDir, downloadsDir := t.TempDir(), t.TempDir()
	t.Setenv("EXPORTS_DIR", exportsDir)
	t.Setenv("DOWNLOADS_DIR", downloadsDir)
	sm := auth.NewSessionManager("direct-frame-fixture")
	e := echo.New()
	stitch_api.RegisterEditor(e.Group("/api"), sm, dbc)
	body, err := json.Marshal(map[string]any{"revision": 0, "operation_key": "direct-frame-success", "frame_time_us": 500_000, "caption_mode": "none"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/"+project.String()+"/frames", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	cookies := httptest.NewRecorder()
	if err := sm.SaveSession(cookies, req, owner.String(), owner.String(), auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	for _, cookie := range cookies.Result().Cookies() {
		req.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	e.ServeHTTP(response, req)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "image/png" || !bytes.HasPrefix(response.Body.Bytes(), []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("direct frame response status=%d content-type=%q body=%d bytes", response.Code, response.Header().Get("Content-Type"), response.Body.Len())
	}
	if response.Header().Get("X-Stitch-Revision") != "0" || response.Header().Get("X-Stitch-Frame-Time-US") != "500000" || response.Header().Get("X-Stitch-Canvas-Width") != "160" || response.Header().Get("X-Stitch-Canvas-Height") != "90" {
		t.Fatalf("frame metadata headers=%v", response.Header())
	}
	var jobs int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("successful direct HTTP frame created %d render jobs", jobs)
	}
	if matches, err := filepath.Glob(filepath.Join(exportsDir, "stitch", "*.png")); err != nil || len(matches) != 0 {
		// The direct renderer returns bytes and should not leave a reusable queued-job asset.
		if err != nil {
			t.Fatal(err)
		}
		t.Fatalf("direct frame left output files: %v", matches)
	}
	for _, dir := range []string{exportsDir, downloadsDir} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("direct frame wrote files under %s: %v", dir, entries)
		}
	}
}

func TestStitchFrameHTTPRejectsStaleRevisionWithoutCreatingJob(t *testing.T) {
	dbc, owner, project := openStitchTest(t)
	ctx := context.Background()
	initial, err := stitch.NewStore(dbc).Enable(ctx, owner, project)
	if err != nil {
		t.Fatal(err)
	}
	sm := auth.NewSessionManager("direct-frame-fixture")
	e := echo.New()
	stitch_api.RegisterEditor(e.Group("/api"), sm, dbc)
	body, err := json.Marshal(map[string]any{"revision": initial.Revision + 1, "operation_key": "direct-frame-stale", "frame_time_us": 0, "format": "png", "quality": "high", "caption_mode": "none"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/"+project.String()+"/frames", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	cookies := httptest.NewRecorder()
	if err := sm.SaveSession(cookies, req, owner.String(), owner.String(), auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	for _, cookie := range cookies.Result().Cookies() {
		req.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	e.ServeHTTP(response, req)
	if response.Code != http.StatusConflict {
		t.Fatalf("stale frame status=%d body=%s", response.Code, response.Body.String())
	}
	var jobs int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("stale direct HTTP frame created %d render jobs", jobs)
	}
}
