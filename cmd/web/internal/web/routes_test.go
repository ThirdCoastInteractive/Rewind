package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
)

// Inspect registrations before Echo overwrites a duplicate method/path.
func TestRouteOwnership(t *testing.T) {
	s := &Webserver{Echo: echo.New(), sessionManager: auth.NewSessionManager("")}
	seen := map[string]bool{}
	s.OnAddRouteHandler = func(_ string, route echo.Route, _ echo.HandlerFunc, _ []echo.MiddlewareFunc) {
		if route.Method == echo.RouteNotFound {
			return
		}
		key := route.Method + " " + route.Path
		if seen[key] {
			t.Errorf("duplicate route %s", key)
		}
		seen[key] = true
	}
	s.registerRoutes(http.NotFoundHandler())
	t.Logf("checked %d route bindings", len(seen))
	for _, key := range []string{
		"GET /admin/settings", "POST /admin/transcription-backfill/align",
		"POST /api/videos/:id/word-align", "GET /api/videos/:id/transcript/progress",
		"GET /api/extension/status/stream", "POST /api/extension/marks", "GET /extension/rewind-chrome.zip",
		"GET /settings", "POST /login", "GET /healthz", "POST /mcp",
		"GET /stitch/projects/:id/thumbnail", "GET /api/stitch/:id/stream", "HEAD /api/stitch/:id/stream",
		"GET /stitch/:id", "GET /review", "GET /exports", "GET /videos/:id/cut",
	} {
		if !seen[key] {
			t.Errorf("missing route %s", key)
		}
	}
}

func TestAdminAndExtensionRouteBoundaries(t *testing.T) {
	s := &Webserver{Echo: echo.New(), sessionManager: auth.NewSessionManager("")}
	s.registerRoutes(http.NotFoundHandler())
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/admin/settings", http.StatusFound},
		{"POST", "/admin/transcription-backfill/align", http.StatusFound},
		{"GET", "/admin/debug/pprof", http.StatusFound},
		{"OPTIONS", "/api/extension/marks", http.StatusNoContent},
		{"GET", "/healthz", http.StatusOK},
	} {
		req := httptest.NewRequest(tc.method, "http://localhost"+tc.path, nil)
		const origin = "chrome-extension://abcd"
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s %s returned %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
		if tc.want == http.StatusFound && rec.Header().Get("Location") != "/login" {
			t.Errorf("missing login redirect for %s", tc.path)
		}
		wantOrigin := ""
		if tc.method == "OPTIONS" {
			wantOrigin = origin
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != wantOrigin {
			t.Errorf("%s allowed origin %q, want %q", tc.path, got, wantOrigin)
		}
	}
}

func TestSharedAdminGroupRetainsRoleAndIdentity(t *testing.T) {
	s := &Webserver{Echo: echo.New(), sessionManager: auth.NewSessionManager("")}
	group := s.registerAdminRoutes(t.TempDir())
	const id = "1691f059-51bc-4683-ac20-974fb2536575"
	group.GET("/identity-check", func(c echo.Context) error {
		user, ok := c.Get("currentUserUUID").(pgtype.UUID)
		if !ok || user.String() != id || c.Get("currentUsername") != "editor" {
			t.Fatal("missing admin identity")
		}
		return c.NoContent(http.StatusNoContent)
	})
	for role, want := range map[auth.AccessLevel]int{auth.AccessUser: http.StatusForbidden, auth.AccessAdmin: http.StatusNoContent} {
		login := httptest.NewRecorder()
		if err := s.sessionManager.SaveSession(login, httptest.NewRequest("GET", "/login", nil), id, "editor", role); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/admin/identity-check", nil)
		for _, cookie := range login.Result().Cookies() {
			req.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		s.ServeHTTP(response, req)
		if response.Code != want {
			t.Errorf("role %v got %d, want %d", role, response.Code, want)
		}
	}
}
