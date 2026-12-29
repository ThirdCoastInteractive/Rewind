//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchHTTPCommandsConflictRetryAndOwnership(t *testing.T) {
	d, owner, project := openStitchTest(t)
	_, other, _ := openStitchTest(t)
	ctx := context.Background()
	store := stitch.NewStore(d)
	initial, err := store.Enable(ctx, owner, project)
	if err != nil {
		t.Fatal(err)
	}
	sm := auth.NewSessionManager("disposable-stitch-http-fixture")
	e := echo.New()
	stitch_api.RegisterEditor(e.Group("/api"), sm, d)
	stitch_api.RegisterEditorMedia(e.Group("/api"), sm, d, t.TempDir())
	base := "/api/stitch/projects/" + project.String()
	request := func(user, method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var payload []byte
		contentType := "application/json"
		if fields, ok := body.(url.Values); ok {
			payload = []byte(fields.Encode())
			contentType = "application/x-www-form-urlencoded"
		} else if body != nil {
			var err error
			payload, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(payload))
		req.Header.Set("Content-Type", contentType)
		if user != "" {
			cookies := httptest.NewRecorder()
			if err := sm.SaveSession(cookies, req, user, user, auth.AccessUser); err != nil {
				t.Fatal(err)
			}
			for _, cookie := range cookies.Result().Cookies() {
				req.AddCookie(cookie)
			}
		}
		res := httptest.NewRecorder()
		e.ServeHTTP(res, req)
		return res
	}
	body := url.Values{"expected_revision": {fmt.Sprint(initial.Revision)}, "action": {"set_title"}, "title": {"HTTP title"}}
	first := request(owner.String(), "POST", base+"/commands", body)
	revision := initial.Revision + 1
	assertStitchEditorPatch(t, first, "#stitch-doc-state", fmt.Sprintf("data-revision>%d</span>", revision))
	assertStitchEditorPatch(t, first, "#stitch-workspace-title", "HTTP title")
	retry := request(owner.String(), "POST", base+"/commands", body)
	assertStitchEditorPatch(t, retry, "#stitch-editor-error", "Revision conflict")
	assertStitchEditorPatch(t, retry, "#stitch-doc-state", fmt.Sprintf("data-revision>%d</span>", revision))
	body.Set("title", "Stale title")
	stale := request(owner.String(), "POST", base+"/commands", body)
	assertStitchEditorPatch(t, stale, "#stitch-editor-error", "Revision conflict")
	// OSS shared viewers can read the document, while private history and
	// all original-project mutations retain the owner boundary.
	for _, path := range []string{"/document", "/history"} {
		if res := request("", "GET", base+path, nil); res.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous read %s: %d %s", path, res.Code, res.Body.String())
		}
	}
	assertStitchEditorPatch(t, request(other.String(), "GET", base+"/document", nil), "#stitch-workspace-title", "HTTP title")
	assertStitchEditorPatch(t, request(other.String(), "GET", base+"/history", nil), "#stitch-editor-error", stitch.ErrNotFound.Error())
	body.Set("expected_revision", fmt.Sprint(revision))
	assertStitchEditorPatch(t, request(other.String(), "POST", base+"/commands", body), "#stitch-editor-error", "project is read only")
	snap, err := store.Get(ctx, owner, project)
	if err != nil || snap.Revision != revision || snap.Document.Title != "HTTP title" {
		t.Fatalf("rejected requests changed state: %+v %v", snap, err)
	}
	undo := request(owner.String(), "POST", base+"/undo", url.Values{"expected_revision": {fmt.Sprint(revision)}})
	assertStitchEditorPatch(t, undo, "#stitch-doc-state", fmt.Sprintf("data-revision>%d</span>", revision+1))
	snap, err = store.Get(ctx, owner, project)
	if err != nil || snap.Document.Title != initial.Document.Title || snap.Revision != revision+1 {
		t.Fatalf("undo state: %+v %v", snap, err)
	}
	history := request(owner.String(), "GET", base+"/history", nil)
	assertStitchEditorPatch(t, history, "#stitch-history-list", "Change project title")
	var pixels bytes.Buffer
	if err := png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	asset, err := store.AddAsset(ctx, owner, project, bytes.NewReader(pixels.Bytes()), "image/png", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assetPath := base + "/assets/" + asset.ID.String()
	if res := request(owner.String(), "GET", assetPath, nil); res.Code != 200 {
		t.Fatalf("asset read: %d %s", res.Code, res.Body.String())
	}
	if res := request(other.String(), "GET", assetPath, nil); res.Code != http.StatusNotFound {
		t.Fatalf("shared read of unreferenced asset: %d", res.Code)
	}
	seed, err := store.Commit(ctx, owner, project, snap.Revision, "render-fixture", stitch.Actor{Kind: "user", ID: owner.String()}, "Add render fixture", []stitch.Operation{{Type: "insert_segment", Segment: &stitch.Segment{Type: "title", DurationUS: 1_000_000}}})
	if err != nil {
		t.Fatal(err)
	}
	renderBody := map[string]any{"revision": seed.Revision, "operation_key": "frame-zero", "frame_time_us": 0, "format": "png", "quality": "high", "caption_mode": "none", "scope": "all"}
	frame := request(owner.String(), "POST", base+"/frames", renderBody)
	if frame.Code != http.StatusOK || frame.Header().Get("Content-Type") != "image/png" || !bytes.HasPrefix(frame.Body.Bytes(), []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("frame at zero: %d %s", frame.Code, frame.Body.String())
	}
	decoded, err := png.Decode(bytes.NewReader(frame.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode frame PNG: %v", err)
	}
	if decoded.Bounds().Dx() != seed.Document.Width || decoded.Bounds().Dy() != seed.Document.Height {
		t.Fatalf("frame PNG dimensions: bounds=%v", decoded.Bounds())
	}
	if frame.Header().Get("X-Stitch-Revision") != fmt.Sprint(seed.Revision) || frame.Header().Get("X-Stitch-Frame-Time-US") != "0" {
		t.Fatalf("frame metadata headers: %v", frame.Header())
	}
	var jobCount int
	if err := d.QueryRow(ctx, "SELECT count(*) FROM stitch_jobs WHERE project_id=$1", project).Scan(&jobCount); err != nil || jobCount != 0 {
		t.Fatalf("direct frame created render jobs: count=%d err=%v", jobCount, err)
	}
	for _, path := range []string{"/frames", "/exports"} {
		renderBody["start_us"], renderBody["end_us"] = 0, 1_000_000
		renderBody["scope"] = "range"
		if res := request(other.String(), "POST", base+path, renderBody); res.Code != 404 {
			t.Fatalf("foreign render %s: %d %s", path, res.Code, res.Body.String())
		}
	}
	if res := request(other.String(), "POST", base+"/proxy", map[string]any{"revision": seed.Revision, "frame_time_us": 0}); res.Code != http.StatusNotFound {
		t.Fatalf("foreign render proxy: %d %s", res.Code, res.Body.String())
	}
	listed := request(owner.String(), "GET", base+"/render-jobs", nil)
	if listed.Code != http.StatusOK {
		t.Fatalf("render job list: %d %s", listed.Code, listed.Body.String())
	}
	var jobs struct {
		Jobs []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &jobs); err != nil {
		t.Fatal(err)
	}
	if len(jobs.Jobs) != 0 {
		t.Fatalf("direct frame unexpectedly queued a render job: %s", listed.Body.String())
	}
	foreignList := request(other.String(), "GET", base+"/render-jobs", nil)
	if foreignList.Code != http.StatusOK || json.Unmarshal(foreignList.Body.Bytes(), &jobs) != nil || len(jobs.Jobs) != 0 {
		t.Fatalf("foreign render list: %d %s", foreignList.Code, foreignList.Body.String())
	}
	_, err = store.Commit(ctx, owner, project, seed.Revision, "image-layer", stitch.Actor{Kind: "user", ID: owner.String()}, "Add image layer", []stitch.Operation{{
		Type: "upsert_overlay",
		Overlay: &stitch.Overlay{
			Kind: "image", AssetID: asset.ID.String(), EndUS: 1_000_000, Width: 2, Height: 2, Opacity: 1, Visible: true,
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res := request(other.String(), "GET", assetPath, nil); res.Code != http.StatusOK || !bytes.Equal(res.Body.Bytes(), pixels.Bytes()) {
		t.Fatalf("shared read of referenced image layer: %d", res.Code)
	}
	if res := request("", "GET", assetPath, nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous asset read: %d", res.Code)
	}
	if _, err := d.Exec(ctx, "UPDATE users SET enabled=false WHERE id=$1", owner); err != nil {
		t.Fatal(err)
	}
	if res := request(owner.String(), "GET", base+"/document", nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("disabled account: %d", res.Code)
	}
}

func TestStitchHTTPYouTube(t *testing.T) {
	d, owner, project := openStitchTest(t)
	_, other, _ := openStitchTest(t)
	ctx := context.Background()
	store := stitch.NewStore(d)
	initial, err := store.Enable(ctx, owner, project)
	if err != nil {
		t.Fatal(err)
	}
	sm := auth.NewSessionManager("disposable-stitch-youtube-fixture")
	e := echo.New()
	stitch_api.RegisterEditor(e.Group("/api"), sm, d)
	base := "/api/stitch/projects/" + project.String()
	request := func(user, method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		if user != "" {
			cookies := httptest.NewRecorder()
			if err := sm.SaveSession(cookies, req, user, user, auth.AccessUser); err != nil {
				t.Fatal(err)
			}
			for _, cookie := range cookies.Result().Cookies() {
				req.AddCookie(cookie)
			}
		}
		res := httptest.NewRecorder()
		e.ServeHTTP(res, req)
		return res
	}
	body := map[string]any{"description": "Hello YouTube", "tags": []string{"clips", "shorts"}}
	put := request(owner.String(), "PUT", base+"/youtube", body)
	if put.Code != http.StatusOK {
		t.Fatalf("youtube put: %d %s", put.Code, put.Body.String())
	}
	var putSnap struct {
		Revision    int64    `json:"revision"`
		Description string   `json:"description"`
		Tags        []string `json:"tags"`
	}
	if err := json.Unmarshal(put.Body.Bytes(), &putSnap); err != nil {
		t.Fatal(err)
	}
	if putSnap.Revision != initial.Revision {
		t.Fatalf("youtube put bumped revision: got %d want %d", putSnap.Revision, initial.Revision)
	}
	if putSnap.Description != "Hello YouTube" {
		t.Fatalf("description: %q", putSnap.Description)
	}
	if len(putSnap.Tags) != 2 || putSnap.Tags[0] != "clips" || putSnap.Tags[1] != "shorts" {
		t.Fatalf("tags: %#v", putSnap.Tags)
	}
	doc := request(owner.String(), "GET", base+"/document", nil)
	assertStitchEditorPatch(t, doc, "#stitch-doc-state", fmt.Sprintf("data-revision>%d</span>", initial.Revision))
	if res := request(other.String(), "PUT", base+"/youtube", body); res.Code != http.StatusUnauthorized && res.Code != http.StatusNotFound {
		t.Fatalf("foreign youtube put: %d %s", res.Code, res.Body.String())
	}
	if res := request("", "PUT", base+"/youtube", body); res.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated youtube put: %d %s", res.Code, res.Body.String())
	}
	long := map[string]any{"description": strings.Repeat("x", 5001), "tags": []string{}}
	if res := request(owner.String(), "PUT", base+"/youtube", long); res.Code != http.StatusBadRequest {
		t.Fatalf("over-long description: %d %s", res.Code, res.Body.String())
	}
	snap, err := store.Get(ctx, owner, project)
	if err != nil || snap.Revision != initial.Revision || snap.Description != "Hello YouTube" {
		t.Fatalf("rejected over-long changed state: %+v %v", snap, err)
	}
	if len(snap.Tags) != 2 || snap.Tags[0] != "clips" || snap.Tags[1] != "shorts" {
		t.Fatalf("persisted tags: %#v", snap.Tags)
	}
}

func assertStitchEditorPatch(t *testing.T, response *httptest.ResponseRecorder, selector, content string) {
	t.Helper()
	if response.Code == http.StatusOK && strings.HasPrefix(response.Header().Get("Content-Type"), "text/event-stream") {
		for _, event := range strings.Split(response.Body.String(), "\n\n") {
			if strings.Contains(event, "data: selector "+selector+"\n") && strings.Contains(event, content) {
				return
			}
		}
	}
	t.Fatalf("expected %q in Datastar patch for %s, got status %d and body %.2000s", content, selector, response.Code, response.Body.String())
}
