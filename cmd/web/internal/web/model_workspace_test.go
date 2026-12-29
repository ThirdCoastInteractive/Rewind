package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/runtime_api"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/editorial"
	"thirdcoast.systems/rewind/internal/modelruntime"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestModelWorkspaceRouting(t *testing.T) {
	old := plugin.Current()
	defer func() { plugin.Reset(); plugin.Use(old) }()
	for _, live := range []bool{false, true} {
		plugin.Reset()
		if live {
			plugin.Use(plugin.Set{Live: editorialLiveBoundary{}})
		}
		e := echo.New()
		runtime_api.Register(e, auth.NewSessionManager("fixture"), nil)
		paths := map[string]bool{}
		for _, route := range e.Routes() {
			paths[route.Method+" "+route.Path] = true
		}
		for _, path := range []string{"/api/models/operations", "/api/models/action", "/api/models/assign", "/settings/models"} {
			require.Equal(t, live, paths["POST "+path], path)
		}
		require.Equal(t, live, paths["GET /api/models"])
		require.Equal(t, live, paths["GET /api/models/operations"])
	}
}

// The web server, authenticated app, database, benchmark worker and compiled
// assets are real. Only the private ML HTTP boundary uses deterministic replies.
func TestModelWorkspacePostgresBrowser(t *testing.T) {
	dsn := os.Getenv("REWIND_EDITORIAL_TEST_URL")
	if dsn == "" || os.Getenv("REWIND_MODEL_BROWSER") != "1" {
		t.Skip("requires isolated browser PostgreSQL and Chromium")
	}
	endpoint := isolatedEditorialBrowserDatabase(t, dsn)
	pool, err := pgxpool.New(t.Context(), endpoint)
	require.NoError(t, err)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	owner := uuid.NewString()
	_, err = pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled,role) VALUES($1,$2,$3,'fixture',true,'admin')", owner, owner, owner+"@test.invalid")
	require.NoError(t, err)
	hardware := obj{"arch": "amd64", "cpus": 12, "ram": 32 << 30, "available": 24 << 30, "disk_total": 128 << 30, "disk_free": 98 << 30, "fingerprint": "fixture"}
	ml := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var result any
		switch r.URL.Path {
		case "/v1/hardware":
			result = hardware
		case "/v1/downloads":
			result = obj{}
		case "/v1/models":
			result = obj{"hardware": hardware, "health": obj{"ollama": "healthy"}, "rows": []obj{{"runtime_id": "ollama", "name": "qwen3.5:9b", "revision": "fixture-version", "capabilities": "completion, tools"}}}
		case "/v1/model":
			result = obj{"digest": "fixture-version"}
		case "/v1/chat":
			var in modelruntime.ChatRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "invalid request", 400)
				return
			}
			msg := obj{"role": "assistant", "content": "READY"}
			if len(in.Tools) > 0 {
				msg["tool_calls"] = []obj{{"function": obj{"name": "inspect_range", "arguments": obj{"start": 12, "end": 96}}}}
			} else if len(in.Messages) > 1 {
				msg["content"] = "cobalt"
			}
			result = obj{"done": true, "message": msg}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer ml.Close()
	t.Setenv("ML_CONTROL_URL", ml.URL)
	t.Setenv("ML_CONTROL_TOKEN", "isolated-test")
	s := &Webserver{Echo: echo.New(), dbc: &db.DatabaseConnection{Pool: pool}, sessionManager: auth.NewSessionManager(uuid.NewString())}
	s.registerEditorialRoutes()
	s.registerModelWorkspace()
	runtime_api.Register(s.Echo, s.sessionManager, s.dbc)
	s.Static("/static", "../../../../static")
	session := httptest.NewRecorder()
	require.NoError(t, s.sessionManager.SaveSession(session, httptest.NewRequest("GET", "/", nil), owner, owner, auth.AccessLevel("admin")))
	cookies := session.Result().Cookies()
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		c := context.WithValue(r.Context(), ctxkeys.AccessLevel, "admin")
		s.ServeHTTP(w, r.WithContext(c))
	}))
	defer app.Close()
	for _, pair := range [][2]string{{"live/agent.model?value=unverified", ""}, {"live", `{"agent.model":"unverified"}`}} {
		req, err := http.NewRequestWithContext(ctx, "PUT", app.URL+"/api/settings/"+pair[0], strings.NewReader(pair[1]))
		require.NoError(t, err)
		resp, err := app.Client().Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusConflict, resp.StatusCode)
	}
	done := make(chan struct{})
	go func() { defer close(done); editorial.RunModelBenchmarks(ctx, s.dbc) }()
	defer func() { cancel(); <-done }()
	cmd := exec.CommandContext(ctx, "node", "../../../../tests/e2e/models-integration.mjs", app.URL)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
}
