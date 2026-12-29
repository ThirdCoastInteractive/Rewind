//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/internal/creative"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestProductionWorkspace(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	dbc, ctx := creatorTestDB(t)
	uid := insertCreatorTestUser(t, dbc)
	s := creative.Service{DB: dbc, UserID: uid, TenantID: db.OSSTenant(), Actor: stitch.Actor{Kind: "user", ID: uid.String()}}
	init := creative.Change{OperationKey: "create", Name: "Production", Put: []creative.Item{{ID: "draft", Kind: "writing", Name: "Scene"}}}
	p, e := s.Apply(ctx, "", init)
	if e != nil {
		t.Fatal(e)
	}
	if again, e := s.Apply(ctx, "", init); e != nil || again.ID != p.ID || again.Revision != 1 {
		t.Fatal(again, e)
	}
	init.Name = "Wrong"
	if _, e = s.Apply(ctx, "", init); !errors.Is(e, creative.ErrConflict) {
		t.Fatal(e)
	}
	other := s
	other.UserID = insertCreatorTestUser(t, dbc)
	if _, e = other.Read(ctx, p.ID, 0); !errors.Is(e, creative.ErrMissing) {
		t.Fatal(e)
	}
	change := creative.Change{OperationKey: "revise", Name: "New cut", ExpectedRevision: 1, DryRun: true}
	if preview, e := s.Apply(ctx, p.ID, change); e != nil || preview.Name != "New cut" {
		t.Fatal(preview, e)
	}
	change.DryRun = false
	if _, e = s.Apply(ctx, p.ID, change); e != nil {
		t.Fatal(e)
	}
	change.OperationKey = "concurrent"
	if _, e = s.Apply(ctx, p.ID, change); !errors.Is(e, creative.ErrConflict) {
		t.Fatal(e)
	}
	p, e = s.Apply(ctx, p.ID, creative.Change{ExpectedRevision: 2, OperationKey: "undo", Restore: 1})
	if e != nil || p.Name != "Production" {
		t.Fatal(p, e)
	}
	if h, e := s.History(ctx, p.ID, 0); e != nil || len(h) != 3 {
		t.Fatal(h, e)
	}
	if l, e := s.List(ctx); e != nil || len(l) != 1 || l[0].Revision != 3 {
		t.Fatal(l, e)
	}

	sm := auth.NewSessionManager("production")
	login := httptest.NewRecorder()
	if e = sm.SaveSession(login, httptest.NewRequest("GET", "/", nil), uid.String(), "producer", auth.AccessUser); e != nil {
		t.Fatal(e)
	}
	server := echo.New()
	content.RegisterCreative(server.Group(""), server.Group("/api"), sm, dbc)
	request := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil).WithContext(ctx)
		for _, c := range login.Result().Cookies() {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		return rec
	}
	if r := request("/creative"); r.Code != http.StatusOK || !bytes.Contains(r.Body.Bytes(), []byte("creative.js")) {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := request("/api/creative/projects/" + p.ID); r.Code != 200 || !json.Valid(r.Body.Bytes()) {
		t.Fatal(r.Code, r.Body.String())
	}
	t.Setenv("DOWNLOADS_DIR", t.TempDir())
	t.Setenv("EXPORTS_DIR", t.TempDir())
	if os.Getenv("REWIND_CREATIVE_BROWSER") == "1" {
		server.Static("/static", "../../static")
		local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, cookie := range login.Result().Cookies() {
				r.AddCookie(cookie)
			}
			server.ServeHTTP(w, r)
		}))
		defer local.Close()
		cmd := exec.Command("node", "../../tests/e2e/creative-production.mjs", local.URL)
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("browser test %v: %s", e, out)
		}
	}

	if _, e = exec.LookPath("ffmpeg"); e != nil {
		t.Skip("ffmpeg missing")
	}
	blob, e := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "anoisesrc=d=1", "-f", "mp3", "pipe:1").Output()
	if e != nil {
		t.Fatal(e)
	}
	key, e := s.SaveBlob(ctx, blob, "audio/mpeg")
	if e != nil {
		t.Fatal(e)
	}
	p, e = s.Apply(ctx, p.ID, creative.Change{OperationKey: "add", ExpectedRevision: 3, Put: []creative.Item{{ID: "take", Kind: "media", Name: "Noise", Data: map[string]any{"blob": key, "mime": "audio/mpeg"}}}})
	if e != nil {
		t.Fatal(e)
	}
	if r := request("/api/creative/media/take?project=" + p.ID); r.Code != 200 || !bytes.Equal(r.Body.Bytes(), blob) {
		t.Fatal("media", r.Code)
	}
	if _, e = s.Run(ctx, p.ID, "archive_media", map[string]any{"expected_revision": 4, "id": "take"}, true); e != nil {
		t.Fatal(e)
	}
	if paths, e := filepath.Glob(filepath.Join(os.Getenv("DOWNLOADS_DIR"), ".upload-spool", "*", "*.mp4")); e != nil || len(paths) != 1 {
		t.Fatal(paths, e)
	}
	p, e = s.Read(ctx, p.ID, 0)
	if e != nil || p.Revision != 5 || p.Items["take"].Data["archive_job"] == nil {
		t.Fatal(p, e)
	}
}
