//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/clip_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestCreativeStitchLibraryBoundedLazyVolume(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	dbc, ctx := creatorTestDB(t)
	owner := insertCreatorTestUser(t, dbc)
	document := stitch.Document{Version: 1, Title: "Volume project", FPS: 30, Width: 1920, Height: 1080, Segments: []stitch.Segment{}, Settings: stitch.Settings{Format: "mp4", Quality: "high"}}
	raw, _ := json.Marshal(document)
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(created_by,title,document) SELECT $1,'Volume project '||n,$2::jsonb FROM generate_series(1,137) n`, owner, raw); err != nil {
		t.Fatal(err)
	}
	sm := auth.NewSessionManager("stitch-volume-test")
	login := httptest.NewRecorder()
	if err := sm.SaveSession(login, httptest.NewRequest("GET", "/", nil), owner.String(), "owner", auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	e.GET("/stitch", content.HandleStitchLibrary(sm, dbc))
	request := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil).WithContext(ctx)
		for _, cookie := range login.Result().Cookies() {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	// Measure the former full-library authorization path on these same exact
	// disposable rows, then the shell and bounded lazy page.
	start := time.Now()
	all, err := dbc.Queries(ctx).ListStitchProjects(ctx, &db.ListStitchProjectsParams{UserID: owner, FolderMode: "all", PageLimit: 137})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		c := e.NewContext(httptest.NewRequest("GET", "/stitch", nil).WithContext(ctx), httptest.NewRecorder())
		if _, err := stitch_api.ReadProject(c, dbc, owner, p.ID); err != nil {
			t.Fatal(err)
		}
	}
	baseline := time.Since(start)
	start = time.Now()
	shell := request("/stitch")
	shellTime := time.Since(start)
	if shell.Code != 200 || !strings.Contains(shell.Body.String(), "Loading projects") || strings.Contains(shell.Body.String(), "Volume project 137") {
		t.Fatal("initial shell eagerly loaded project rows")
	}
	invalid := request("/stitch?results=1&folder=invalid")
	if invalid.Code != 200 || !strings.Contains(invalid.Body.String(), "RewindStitchLibrary?.load('/stitch', 'replace')") || strings.Contains(invalid.Body.String(), "<html") {
		t.Fatal("invalid results route followed a full HTML redirect")
	}
	start = time.Now()
	results := request("/stitch?results=1")
	pageTime := time.Since(start)
	body := results.Body.String()
	if count := strings.Count(body, "data-stitch-project-id="); results.Code != 200 || count != 24 || !strings.Contains(body, ">Next</a>") {
		t.Fatalf("unexpected first page: status=%d rows=%d next=%t", results.Code, count, strings.Contains(body, ">Next</a>"))
	}
	seen := map[string]bool{}
	for offset := int32(0); offset < 137; offset += 24 {
		rows, err := dbc.Queries(ctx).ListStitchProjects(ctx, &db.ListStitchProjectsParams{UserID: owner, FolderMode: "all", PageLimit: 25, PageOffset: offset})
		if err != nil || len(rows) > 25 {
			t.Fatalf("bounded candidates len=%d err=%v", len(rows), err)
		}
		if len(rows) > 24 {
			rows = rows[:24]
		}
		for _, p := range rows {
			if seen[p.ID.String()] {
				t.Fatal("page repeated project")
			}
			seen[p.ID.String()] = true
		}
	}
	if len(seen) != 137 {
		t.Fatalf("pagination lost projects: %d", len(seen))
	}
	t.Log(fmt.Sprintf("137-project old authorization path=%s; lazy shell=%s; first24 validated results=%s", baseline, shellTime, pageTime))
}

func TestCreativeSharedCopyOSS(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	owner, viewer := insertCreatorTestUser(t, dbc), insertCreatorTestUser(t, dbc)
	video := insertCreatorTestVideo(t, dbc, owner, pgtype.UUID{}, "", 10, 1)
	clip, err := q.CreateClip(ctx, &db.CreateClipParams{VideoID: video, StartTs: 0, EndTs: 2, Duration: 2, Title: "Shared source", CreatedBy: owner, Tags: []byte("[]")})
	if err != nil {
		t.Fatal(err)
	}
	document := stitch.Document{Version: 1, Title: "Original", FPS: 30, Width: 1920, Height: 1080, Segments: []stitch.Segment{{ID: "a", Type: "clip", ClipID: clip.ID.String(), DurationUS: 1_000_000}}, Settings: stitch.Settings{Format: "mp4", Quality: "high"}}
	raw, _ := json.Marshal(document)
	project, err := q.CreateStitchProject(ctx, &db.CreateStitchProjectParams{CreatedBy: owner, Title: "Original", Document: raw})
	if err != nil {
		t.Fatal(err)
	}
	store := stitch.NewStore(dbc)
	libraryProjects, err := q.ListStitchProjects(ctx, &db.ListStitchProjectsParams{FolderMode: "all", PageLimit: 25})
	if err != nil {
		t.Fatal(err)
	}
	var canonicalCount int
	for _, listed := range libraryProjects {
		if listed.ID != project {
			continue
		}
		var segments []json.RawMessage
		if err := json.Unmarshal(listed.Segments, &segments); err != nil {
			t.Fatal(err)
		}
		canonicalCount = len(segments)
	}
	if canonicalCount != 1 {
		t.Fatalf("canonical library segment count=%d, expected1 despite empty legacy array", canonicalCount)
	}
	legacyProject, err := q.CreateStitchProject(ctx, &db.CreateStitchProjectParams{CreatedBy: owner, Title: "Legacy"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET segments='[{"type":"title","text":"One"},{"type":"title","text":"Two"}]'::jsonb WHERE id=$1`, legacyProject); err != nil {
		t.Fatal(err)
	}
	legacyRows, err := q.ListStitchProjects(ctx, &db.ListStitchProjectsParams{FolderMode: "all", PageLimit: 25})
	if err != nil {
		t.Fatal(err)
	}
	var legacyCount int
	for _, listed := range legacyRows {
		if listed.ID != legacyProject {
			continue
		}
		var segments []json.RawMessage
		if err := json.Unmarshal(listed.Segments, &segments); err != nil {
			t.Fatal(err)
		}
		legacyCount = len(segments)
	}
	if legacyCount != 2 {
		t.Fatalf("legacy library segment count=%d, expected2", legacyCount)
	}
	// Immutable overlay metadata remains readable through a validated shared
	// project, and a copy remaps its ID without copying the underlying media.
	assetID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_assets(id,project_id,owner_id,hash,path,mime,width,height,size) VALUES($1,$2,$3,'test-overlay-hash','/disposable/overlay.png','image/png',1,1,4)`, assetID, project, owner); err != nil {
		t.Fatal(err)
	}
	document.Overlays = []stitch.Overlay{{ID: "overlay", Kind: "image", AssetID: assetID.String(), EndUS: 1_000_000, Width: 1, Height: 1, Opacity: 1, Visible: true}}
	raw, _ = json.Marshal(document)
	if _, err := dbc.Pool.Exec(ctx, "UPDATE stitch_projects SET document=$1 WHERE id=$2", raw, project); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetAsset(ctx, viewer, project, assetID); !errors.Is(err, stitch.ErrNotFound) {
		t.Fatalf("asset readable without an editor grant: %v", err)
	}
	if err := q.InsertStitchEditorGrant(ctx, &db.InsertStitchEditorGrantParams{ProjectID: project, UserID: viewer}); err != nil {
		t.Fatal(err)
	}
	if asset, err := store.GetAsset(ctx, viewer, project, assetID); err != nil || asset.ProjectID != project {
		t.Fatalf("shared overlay asset unavailable: %v", err)
	}
	if err := q.DeleteStitchEditorGrant(ctx, &db.DeleteStitchEditorGrantParams{ProjectID: project, UserID: viewer}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadShared(ctx, viewer, project); err != nil {
		t.Fatalf("shared snapshot denied: %v", err)
	}
	copy, err := store.CopyShared(ctx, viewer, project)
	if err != nil {
		t.Fatal(err)
	}
	row, err := q.GetStitchProject(ctx, copy)
	if err != nil || row.CreatedBy != viewer {
		t.Fatalf("copy ownership/folder invalid: %v", err)
	}
	copySnapshot, err := store.ReadShared(ctx, viewer, copy)
	if err != nil || len(copySnapshot.Document.Overlays) != 1 || copySnapshot.Document.Overlays[0].AssetID == assetID.String() {
		t.Fatalf("copy did not remap overlay asset: %v", err)
	}
	var copiedAssetID pgtype.UUID
	if err := copiedAssetID.Scan(copySnapshot.Document.Overlays[0].AssetID); err != nil {
		t.Fatal(err)
	}
	copiedAsset, err := store.GetAsset(ctx, viewer, copy, copiedAssetID)
	if err != nil || copiedAsset.Path != "/disposable/overlay.png" {
		t.Fatalf("immutable asset reference changed: %v", err)
	}
	if _, err := store.GetAsset(ctx, viewer, copy, assetID); !errors.Is(err, stitch.ErrNotFound) {
		t.Fatal("asset crossed project boundary")
	}
	original, err := q.GetStitchProject(ctx, project)
	if err != nil || original.Title != "Original" {
		t.Fatalf("copy changed original: %v", err)
	}
	var revision int64
	var folder pgtype.UUID
	if err := dbc.Pool.QueryRow(ctx, "SELECT revision FROM stitch_projects WHERE id=$1", project).Scan(&revision); err != nil || revision != 0 {
		t.Fatalf("original revision changed: %v", err)
	}
	if err := dbc.Pool.QueryRow(ctx, "SELECT folder_id FROM stitch_projects WHERE id=$1", copy).Scan(&folder); err != nil || folder.Valid {
		t.Fatalf("copy retained owner folder: %v", err)
	}
	if _, err := store.Commit(ctx, viewer, project, 0, "forbidden", stitch.Actor{Kind: "user", ID: viewer.String()}, "edit", []stitch.Operation{{Type: "rename_project", Title: "Wrong"}}); !errors.Is(err, stitch.ErrNotFound) {
		t.Fatal("shared original mutation allowed")
	}
	saved, err := q.IsUserVideoSaved(ctx, &db.IsUserVideoSavedParams{UserID: viewer, VideoID: video})
	if err != nil || saved {
		t.Fatal("passive read/copy enrolled video in Mine")
	}
	// HTTP copying works for the viewer; updating the original remains denied.
	if _, err := q.GetVideoByID(ctx, video); err != nil {
		t.Fatalf("HTTP source fixture lookup: %v", err)
	}
	sm := auth.NewSessionManager("disposable-test-session-secret")
	loginReq := httptest.NewRequest("GET", "/", nil)
	loginRec := httptest.NewRecorder()
	if err := sm.SaveSession(loginRec, loginReq, viewer.String(), "viewer", auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	e.POST("/clips/:id/copy", clip_api.HandleCopy(sm, dbc))
	e.PUT("/clips/:id", clip_api.HandleUpdate(sm, dbc))
	e.POST("/clips/:id/export", clip_api.HandleEnqueueExport(sm, dbc))
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		requestCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		req = req.WithContext(requestCtx)
		for _, cookie := range loginRec.Result().Cookies() {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	if got := request("POST", "/clips/"+clip.ID.String()+"/copy", ""); got.Code != 303 {
		t.Fatalf("copy HTTP=%d %s", got.Code, got.Body.String())
	}
	if got := request("PUT", "/clips/"+clip.ID.String(), `{"clipTitle":"wrong"}`); got.Code != 403 {
		t.Fatalf("original mutation HTTP=%d", got.Code)
	}
	if got := request("POST", "/clips/"+clip.ID.String()+"/export", `{"format":"mp4","quality":"high","censor":{"enabled":false}}`); got.Code != 200 {
		t.Fatalf("shared export HTTP=%d %s", got.Code, got.Body.String())
	}
	var ownExports int
	if err := dbc.Pool.QueryRow(ctx, "SELECT count(*) FROM clip_exports WHERE clip_id=$1 AND created_by=$2", clip.ID, viewer).Scan(&ownExports); err != nil || ownExports != 1 {
		t.Fatalf("viewer export ownership count=%d err=%v", ownExports, err)
	}
	originalClip, err := q.GetClip(ctx, clip.ID)
	if err != nil || originalClip.Title != "Shared source" || originalClip.CreatedBy != owner {
		t.Fatal("reuse changed original clip")
	}
}

type creativeScopeAuth struct {
	integrationScopeAuth
	scopes map[string]string
	actor  *plugin.Actor
}

func (a *creativeScopeAuth) Current(*http.Request) (*plugin.Actor, error) { return a.actor, nil }

type creativeScopeGuards struct{}

func (creativeScopeGuards) Allow(_ context.Context, a *plugin.Actor, _, _ string) bool {
	return a != nil
}

func (a *creativeScopeAuth) WorkspaceForUser(_ context.Context, user string) (string, error) {
	return a.scopes[user], nil
}

func TestCreativeSharedCopyTenantBoundary(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	owner, viewer := insertCreatorTestUser(t, dbc), insertCreatorTestUser(t, dbc)
	one, two := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := insertCreatorTestVideo(t, dbc, owner, pgtype.UUID{}, "", 10, 1)
	if _, err := dbc.Pool.Exec(ctx, "UPDATE videos SET tenant_id=$1 WHERE id=$2", one, video); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(stitch.Document{Version: 1, Title: "Private", FPS: 30, Width: 1920, Height: 1080, Segments: []stitch.Segment{{ID: "a", Type: "video", VideoID: video.String(), DurationUS: 1_000_000}}})
	project, err := q.CreateStitchProject(ctx, &db.CreateStitchProjectParams{CreatedBy: owner, Title: "Private", Document: raw})
	if err != nil {
		t.Fatal(err)
	}
	scopes := map[string]string{owner.String(): one.String(), viewer.String(): two.String()}
	plugin.Use(plugin.Set{Authn: &creativeScopeAuth{scopes: scopes}, Live: &integrationScopeLive{}})
	store := stitch.NewStore(dbc)
	if _, err := store.ReadShared(ctx, viewer, project); err == nil {
		t.Fatal("foreign tenant read allowed")
	}
	if _, err := store.CopyShared(ctx, viewer, project); err == nil {
		t.Fatal("foreign tenant copy allowed")
	}
	scopes[viewer.String()] = one.String()
	if _, err := store.ReadShared(ctx, viewer, project); err != nil {
		t.Fatalf("same tenant read denied: %v", err)
	}
	if _, err := store.CopyShared(ctx, viewer, project); err != nil {
		t.Fatalf("same tenant copy denied: %v", err)
	}
	scopes[viewer.String()] = two.String()
	// Empty projects also respect creator workspace, without relying on sources.
	if _, err := dbc.Pool.Exec(ctx, "UPDATE stitch_projects SET document=jsonb_set(document,'{segments}','[]') WHERE id=$1", project); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadShared(ctx, viewer, project); err == nil {
		t.Fatal("empty foreign project leaked")
	}
	// An owner switching the active workspace cannot bypass source/tenant
	// checks through the library, direct editor URL, or document API.
	active := &creativeScopeAuth{scopes: scopes, actor: &plugin.Actor{UserID: owner.String(), Name: "owner", TenantID: two.String()}}
	plugin.Use(plugin.Set{Authn: active, Authz: creativeScopeGuards{}, Live: &integrationScopeLive{}})
	sm := auth.NewSessionManager("disposable-tenant-test")
	e := echo.New()
	stitch_api.RegisterEditor(e.Group("/api"), sm, dbc)
	e.GET("/stitch", content.HandleStitchLibrary(sm, dbc))
	e.GET("/stitch/:id", content.HandleStitchEditor(sm, dbc))
	for _, path := range []string{"/api/stitch/projects/" + project.String() + "/document", "/stitch/" + project.String()} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 404 {
			t.Fatalf("foreign active workspace %s HTTP=%d %s", path, rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest("GET", "/stitch?results=1", nil))
	if strings.Contains(rec.Body.String(), "Private") {
		t.Fatal("owned title leaked across active workspace")
	}
}
