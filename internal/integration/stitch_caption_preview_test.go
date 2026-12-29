//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestCaptionPreviewHTTPDoesNotWriteJobsOrHistory(t *testing.T) {
	t.Setenv("SESSION_SECRET", "caption-preview-fixture-secret-at-least-32-bytes")
	dbc, owner, project := openStitchTest(t)
	ctx := context.Background()
	document := stitch.Document{
		Version: stitch.CurrentVersion, Title: "Caption preview fixture", FPS: 24, Width: 1080, Height: 1920,
		Segments: []stitch.Segment{{ID: "black", Type: "gap", StartUS: 0, DurationUS: 2_000_000}},
		Captions: []stitch.Caption{{ID: "caption-a", SegmentID: "black", Text: "A preview without a queued render", StartUS: 0, EndUS: 2_000_000, Alignment: "valid"}},
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE stitch_projects SET title=$1,document=$2,document_version=$3,revision=0,editor_enabled=true WHERE id=$4`, document.Title, encoded, stitch.CurrentVersion, project); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is required for a caption preview render")
	}
	t.Setenv("EXPORTS_DIR", t.TempDir())
	t.Setenv("DOWNLOADS_DIR", t.TempDir())
	e := echo.New()
	sm := auth.NewSessionManager("caption-preview-fixture")
	stitch_api.RegisterEditor(e.Group("/api"), sm, dbc)
	signals, err := json.Marshal(map[string]any{
		"revision": 0, "time_seconds": 0.5, "canvas_width": 1080, "canvas_height": 1920,
		"caption_ids_text": "caption-a",
		"caption": map[string]any{
			"max_lines": 2, "max_chars_per_line": 24, "chunk_words": 2, "animation": "none",
			"custom_style": stitch.CaptionStyle{Font: "Anton", FontSize: 64, Color: "#ffffff", OutlineColor: "#000000", OutlineWidth: 2, X: 540, Y: 1680},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/"+project.String()+"/captions/preview", bytes.NewReader(signals))
	req.Header.Set("Content-Type", "application/json")
	cookieResponse := httptest.NewRecorder()
	if err := sm.SaveSession(cookieResponse, req, owner.String(), owner.String(), auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	for _, cookie := range cookieResponse.Result().Cookies() {
		req.AddCookie(cookie)
	}
	var jobsBefore, editsBefore int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&jobsBefore); err != nil {
		t.Fatal(err)
	}
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_edits WHERE project_id=$1`, project).Scan(&editsBefore); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	e.ServeHTTP(response, req)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Preview ready.") || !strings.Contains(response.Body.String(), "/api/stitch/") {
		t.Fatalf("caption preview response status=%d body=%s", response.Code, response.Body.String())
	}
	var jobsAfter, editsAfter int
	var revisionAfter int64
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1`, project).Scan(&jobsAfter); err != nil {
		t.Fatal(err)
	}
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM stitch_edits WHERE project_id=$1`, project).Scan(&editsAfter); err != nil {
		t.Fatal(err)
	}
	if err := dbc.QueryRow(ctx, `SELECT revision FROM stitch_projects WHERE id=$1`, project).Scan(&revisionAfter); err != nil {
		t.Fatal(err)
	}
	if jobsAfter != jobsBefore || editsAfter != editsBefore || revisionAfter != 0 {
		t.Fatalf("caption preview wrote project state: jobs %d->%d, edits %d->%d, revision=%d", jobsBefore, jobsAfter, editsBefore, editsAfter, revisionAfter)
	}
}
