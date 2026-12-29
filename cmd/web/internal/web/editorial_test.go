package web

import (
	"bytes"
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
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/editorial"
	"thirdcoast.systems/rewind/internal/mcp"
)

func TestEditorialHTTPRouteInventory(t *testing.T) {
	s := &Webserver{Echo: echo.New(), sessionManager: auth.NewSessionManager(uuid.NewString())}
	s.registerEditorialRoutes()
	paths := editorialSpec()["paths"].(obj)
	for name, spec := range editorial.Catalog {
		path := "/" + spec.Group + "/" + name
		require.Contains(t, paths, path)
		r := httptest.NewRequest(http.MethodPost, "/api/v1"+path, nil)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		require.Equal(t, 401, rec.Code, path)
	}
}

func TestEditorialHTTPOpenAPI(t *testing.T) {
	s := &Webserver{Echo: echo.New()}
	s.registerEditorialRoutes()
	doc := editorialSpec()
	require.Len(t, doc["components"].(obj)["securitySchemes"], 2)
	paths := doc["paths"].(obj)
	ids := map[string]bool{}
	for _, route := range s.Routes() {
		if !strings.HasPrefix(route.Path, "/api/v1/") || (route.Method != "GET" && route.Method != "POST") {
			continue
		}
		path := editorialOpenPath(strings.TrimPrefix(route.Path, "/api/v1"))
		require.Contains(t, paths, path)
		item := paths[path].(obj)
		method := strings.ToLower(route.Method)
		require.Contains(t, item, method, path)
		operation := item[method].(obj)
		name := operation["operationId"].(string)
		require.False(t, ids[name], name)
		ids[name] = true
		if route.Method == "POST" {
			require.Contains(t, operation, "requestBody")
		}
		for _, segment := range strings.Split(path, "/") {
			if !strings.HasPrefix(segment, "{") {
				continue
			}
			found := false
			for _, p := range operation["parameters"].([]obj) {
				if p["in"] == "path" && p["name"] == strings.Trim(segment, "{}") && p["required"] == true {
					found = true
				}
			}
			require.True(t, found, path)
		}
		responses := operation["responses"].(obj)
		for _, code := range []string{"400", "401", "403", "404", "409", "415", "500"} {
			require.Contains(t, responses, code)
		}
		success, mime := "200", "application/json"
		if name == "resource_delegate" {
			success = "202"
		}
		if name == "events" {
			mime = "text/event-stream"
		}
		require.Contains(t, responses[success].(obj)["content"].(obj)[mime], "schema")
	}
	require.Len(t, ids, len(editorial.Catalog)+len(editorialResources)+5)
	b, err := json.Marshal(doc)
	require.NoError(t, err)
	require.NotContains(t, string(b), `"$ref":"#/components/schemas/"`)
}

// This suite only accepts an explicitly configured disposable migrated database.
// All users, credentials, source media records and presets belong to this run.
func TestEditorialHTTPPostgres(t *testing.T) {
	dsn := os.Getenv("REWIND_EDITORIAL_TEST_URL")
	if dsn == "" {
		t.Skip("set REWIND_EDITORIAL_TEST_URL to a disposable migrated Rewind database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	browser := os.Getenv("REWIND_EDITORIAL_BROWSER") == "1"
	if browser {
		dsn = isolatedEditorialBrowserDatabase(t, dsn)
	}
	config, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	// Match the application's tsvector codec for loaded source metadata.
	config.AfterConnect = func(_ context.Context, c *pgx.Conn) error {
		c.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: &pgtype.TextCodec{}})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	require.NoError(t, err)
	defer pool.Close()
	s := &Webserver{Echo: echo.New(), dbc: &db.DatabaseConnection{Pool: pool}, sessionManager: auth.NewSessionManager(uuid.NewString())}
	s.registerEditorialRoutes()
	owner, other, source := uuid.NewString(), uuid.NewString(), uuid.NewString()
	preset := "Fixture " + owner
	defer func() {
		if browser {
			return
		} // The isolated browser database is dropped after pool.Close.
		clean, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		for _, q := range []string{
			"DELETE FROM editorial_events WHERE user_id=$1",
			"DELETE FROM editorial_profiles WHERE changed_by=$1",
			"DELETE FROM editorial_jobs WHERE owner_id=$1",
			"DELETE FROM agent_delegated_messages WHERE user_id=$1",
			"DELETE FROM agent_events WHERE run_id IN (SELECT id FROM agent_runs WHERE user_id=$1)",
			"DELETE FROM agent_tool_calls WHERE run_id IN (SELECT id FROM agent_runs WHERE user_id=$1)",
			"DELETE FROM agent_runs WHERE user_id=$1",
			"DELETE FROM agent_conversations WHERE user_id=$1",
			"DELETE FROM agent_activity_events WHERE session_id IN (SELECT id FROM agent_activity_sessions WHERE user_id=$1)",
			"DELETE FROM agent_activity_sessions WHERE user_id=$1",
			"DELETE FROM videos WHERE archived_by=$1",
			"DELETE FROM api_tokens WHERE user_id=$1",
			"DELETE FROM users WHERE id=$1",
		} {
			for _, id := range []string{owner, other} {
				_, err := pool.Exec(clean, q, id)
				if err != nil {
					t.Errorf("cleaning fixture: %s: %v", q, err)
				}
			}
		}
	}()
	for _, id := range []string{owner, other} {
		_, err = pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled,role) VALUES($1,$2,$3,'fixture',true,'admin')", id, id, id+"@test.invalid")
		require.NoError(t, err)
	}
	_, err = pool.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,duration_seconds,uploader,upload_date) VALUES($1,$2,$3,$4,3600,$5,NULL)", source, "fixture-"+source, owner, "Commentary "+source, "FixtureOwner"+owner)
	require.NoError(t, err)
	token := func(id string, scopes ...string) string {
		key := uuid.NewString()
		_, err := pool.Exec(ctx, "INSERT INTO api_tokens(user_id,name,token_hash,scopes) VALUES($1,$2,$3,$4)", id, "HTTP "+uuid.NewString(), mcp.HashToken(key), scopes)
		require.NoError(t, err)
		return key
	}
	read := token(owner, "mcp:read")
	editor := token(owner, "mcp:read", "mcp:write")
	trusted := token(owner, "mcp:read", "mcp:write", "clipping:profiles:write")
	stranger := token(other, "mcp:read", "mcp:write")
	session := httptest.NewRecorder()
	require.NoError(t, s.sessionManager.SaveSession(session, httptest.NewRequest("GET", "/", nil), owner, owner, auth.AccessLevel("admin")))
	call := func(credential, path string, in obj, want int) obj {
		t.Helper()
		method := "GET"
		if in != nil {
			method = "POST"
		}
		b, err := json.Marshal(in)
		require.NoError(t, err)
		req := httptest.NewRequest(method, "/api/v1/"+path, bytes.NewReader(b)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		if credential == "session" {
			for _, c := range session.Result().Cookies() {
				req.AddCookie(c)
			}
		} else {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code, "%s: %s", path, rec.Body.String())
		var out obj
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	call("invalid", "catalog", nil, 401)
	require.Contains(t, call(read, "models/get_processing_schedule", obj{}, 200), "preferences")
	for _, restricted := range []string{read, token(other, "mcp:read", "mcp:write", "clipping:editor")} {
		call(restricted, "models/update_processing_preferences", obj{"operation_key": "denied", "preferences": obj{"quality": "fast"}}, 403)
	}
	call(token(other, "mcp:write"), "videos", nil, 403)
	badMedia := httptest.NewRequest(http.MethodPost, "/api/v1/clipping-jobs", strings.NewReader("{}"))
	badMedia.Header.Set("Authorization", "Bearer "+editor)
	badMedia.Header.Set("Content-Type", "application/jsonp")
	badResponse := httptest.NewRecorder()
	s.ServeHTTP(badResponse, badMedia)
	require.Equal(t, 415, badResponse.Code)
	require.Len(t, call(read, "catalog", nil, 200), len(editorial.Catalog))
	call(editor, "openapi.json", nil, 200)
	require.True(t, call(read, "agent-connections/test_agent_connection", obj{}, 200)["authenticated"].(bool))
	require.Len(t, call(read, "agent-connections", nil, 200)["items"], 1)
	require.Len(t, call("session", "agent-connections", nil, 200)["items"], 3)
	require.Len(t, call("session", "videos?q="+source, nil, 200)["items"], 1)
	require.Len(t, call("session", "videos?q=FixtureOwner"+owner, nil, 200)["items"], 1)
	call(editor, "clipping-jobs", obj{"invalid": true}, 400)
	input := obj{"title": "December 10 commentary", "video_ids": []string{source}, "formats": []string{"longform", "shortform"}, "operation_key": "start"}
	call(read, "clipping-jobs", input, 403)
	job := call(editor, "clipping-jobs", input, 200)
	require.Equal(t, job, call(editor, "clipping-jobs/create_clipping_job", input, 200))
	input["title"] = "Duplicate key"
	call(editor, "clipping-jobs", input, 409)
	jobID := job["id"].(string)
	call(stranger, "clipping-jobs/"+jobID, nil, 404)
	call(editor, "clipping-jobs/"+jobID+"/delegate", obj{"operation_key": "delegate"}, 403)
	run := call("session", "clipping-jobs/"+jobID+"/delegate", obj{"operation_key": "delegate"}, 202)
	require.Equal(t, run, call("session", "clipping-jobs/"+jobID+"/delegate", obj{"operation_key": "delegate"}, 202))
	require.Len(t, call("session", "clipping-jobs/"+jobID, nil, 200)["runs"], 1)
	require.Equal(t, jobID, call("session", "clipping-jobs/"+jobID, nil, 200)["id"])
	require.Len(t, call(editor, "clipping-jobs", nil, 200)["items"], 1)
	tasks := job["tasks"].([]any)
	require.NotEmpty(t, tasks)
	task := tasks[0].(obj)
	claim := obj{"job_id": jobID, "task_id": task["id"], "expected_revision": task["revision"], "operation_key": "claim"}
	leased := call(editor, "clipping-jobs/claim_clipping_task", claim, 200)
	call(trusted, "clipping-jobs/claim_clipping_task", claim, 409)
	claim["expected_revision"] = leased["revision"]
	claim["operation_key"] = "progress"
	claim["checkpoint"] = obj{"summary": "Checked recording"}
	call(editor, "clipping-jobs/checkpoint_clipping_task", claim, 200)
	candidate := obj{"title": "The reaction", "format": "shortform", "state": "selected", "ranges": []obj{{"video_id": source, "start_us": 2000000, "end_us": 98000000}}, "evidence": obj{"hook": "A critical question"}}
	call("session", "editorial-candidates", obj{"job_id": jobID, "candidates": []obj{candidate}, "operation_key": "select"}, 200)
	require.Len(t, call(editor, "editorial-candidates?job_id="+jobID, nil, 200)["items"], 1)
	coverage := call("session", "episodes/"+source+"/coverage?job_id="+jobID, nil, 200)
	require.Equal(t, float64(3600000000), coverage["eligible_us"])
	cfg := obj{"scope": "preset", "target": preset, "expected_revision": 0, "values": obj{"seconds_min": 90}, "operation_key": "profile"}
	call(editor, "clipping-profiles", cfg, 403)
	call(trusted, "clipping-profiles", cfg, 200)
	cfg["operation_key"] = "stale"
	call("session", "clipping-profiles", cfg, 409)
	cfg["expected_revision"] = 1
	cfg["values"] = obj{"seconds_min": 105}
	call("session", "clipping-profiles", cfg, 200)
	call(trusted, "clipping-profiles/restore_profile_revision", obj{"scope": "preset", "target": preset, "expected_revision": 2, "restore_revision": 1, "operation_key": "restore"}, 200)
	p := call(editor, "clipping-profiles/get_clipping_profile", obj{"preset": preset}, 200)
	require.Equal(t, float64(90), p["values"].(obj)["seconds_min"])
	_, err = pool.Exec(ctx, "UPDATE api_tokens SET revoked_at=now() WHERE token_hash=$1", mcp.HashToken(editor))
	require.NoError(t, err)
	call(editor, "catalog", nil, 401)
	if browser {
		t.Run("Browser", func(t *testing.T) {
			editorialRecording(t, s, source)
			s.Static("/static", "../../../../static")
			s.GET("/review", content.HandleStitchReviewGallery(s.sessionManager, s.dbc))
			s.GET("/review/queue", content.HandleStitchReview(s.sessionManager, s.dbc))
			s.registerEditorRoutes(s.Group("/api"), os.Getenv("EXPORTS_DIR"))
			s.registerSettingsRoutes()
			s.POST("/mcp", echo.WrapHandler(mcp.Handler(t.Context(), s.dbc, nil)))
			// Supply only this fixture's cookie on the private test server.
			// The template, bundled frontend, API routes and database are real.
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for _, c := range session.Result().Cookies() {
					r.AddCookie(c)
				}
				ctx := context.WithValue(r.Context(), ctxkeys.AccessLevel, "admin")
				ctx = context.WithValue(ctx, ctxkeys.UISection, r.URL.Query().Get("section"))
				s.ServeHTTP(w, r.WithContext(ctx))
			}))
			defer httpServer.Close()
			testCtx, stop := context.WithTimeout(context.Background(), 90*time.Second)
			defer stop()
			cmd := exec.CommandContext(testCtx, "node", "../../../../tests/e2e/clipping-browser.mjs", httpServer.URL, source)
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
			testEditorialBrowserReview(t, s, httpServer.URL, owner, source, trusted, call)
		})
	}
}
