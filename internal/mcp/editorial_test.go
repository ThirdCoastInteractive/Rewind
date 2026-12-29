package mcp

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/editorial"
	"thirdcoast.systems/rewind/internal/stitch"
	"time"
)

func TestEditorialObserver(t *testing.T) {
	require.True(t, ClippingTool("claim_range"))
	require.False(t, observerTool("claim_range"))
	for _, name := range []string{"unlock_uploaded_stitch", "publish_stitch_youtube", "post_youtube_comment", "set_youtube_thumbnail", "update_settings", "return_for_revision", "archive_stitch_project", "wiki_put"} {
		require.False(t, ClippingTool(name), name)
	}
	for n, s := range editorial.Catalog {
		require.Equal(t, !s.Write, observerTool(n), n)
	}
	for _, n := range []string{"stitch_apply", "publish_stitch_youtube", "wiki_put", "create_clip", "delete_video", "mark_stitch_ready_for_review", "stitch_inspect", "unknown_action"} {
		require.False(t, observerTool(n), n)
	}
}

func exerciseEditorialHTTP(t *testing.T, d *db.DatabaseConnection, u pgtype.UUID) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	key := uuid.NewString()
	_, err := d.Exec(ctx, "INSERT INTO api_tokens(user_id,name,token_hash,scopes) VALUES($1,'fixture',$2,ARRAY['mcp:read','mcp:write','clipping:editor'])", u, HashToken(key))
	require.NoError(t, err)
	web := httptest.NewServer(Handler(ctx, d, nil))
	defer web.Close()
	if os.Getenv("REWIND_TEST_CODEX") == "1" {
		t.Run("codex", func(t *testing.T) { testCodexInventory(t, web.URL+"/mcp", key) })
	}
	sid := ""
	post := func(body string, status int) string {
		t.Helper()
		req, e := http.NewRequestWithContext(ctx, "POST", web.URL+"/mcp", strings.NewReader(body))
		require.NoError(t, e)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+key)
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		res, e := web.Client().Do(req)
		require.NoError(t, e)
		defer res.Body.Close()
		b, e := io.ReadAll(res.Body)
		require.NoError(t, e)
		require.Equal(t, status, res.StatusCode, string(b))
		if sid == "" {
			sid = res.Header.Get("Mcp-Session-Id")
		}
		return string(b)
	}
	post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"fresh-client","version":"1"}}}`, 200)
	require.NotEmpty(t, sid)
	post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202)
	inventory := post(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, 200)
	for op := range editorial.Catalog {
		require.Contains(t, inventory, op)
	}
	test := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"test_agent_connection","arguments":{}}}`
	reply := post(test, 200)
	require.Contains(t, reply, "authenticated")
	require.Contains(t, reply, "external")
	require.NotContains(t, reply, key)
	require.Contains(t, post(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_processing_schedule","arguments":{}}}`, 200), "preferences")
	require.Contains(t, post(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"install_model","arguments":{"model":"qwen3.5:4b","operation_key":"deny","options":{"accept_license":true}}}}`, 200), "permission denied")
	require.NotContains(t, inventory, `"name":"manage_model"`)
	denied := post(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"publish_stitch_youtube","arguments":{}}}`, 200)
	require.Contains(t, denied, "permission denied")
	_, err = d.Exec(ctx, "UPDATE api_tokens SET revoked_at=now() WHERE token_hash=$1", HashToken(key))
	require.NoError(t, err)
	post(test, 401)
}
func TestEditorialSession(t *testing.T) {
	dsn := os.Getenv("REWIND_EDITORIAL_TEST_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	cfg, e := pgxpool.ParseConfig(dsn)
	require.NoError(t, e)
	// Browser tests may be running with another media root in the same
	// disposable database. Never let one test's workers claim another's work.
	schema := "mcp_preview_" + uuid.NewString()[:8]
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		c.TypeMap().RegisterType(&pgtype.Type{Name: "tsvector", OID: 3614, Codec: &pgtype.TextCodec{}})
		return nil
	}
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, e)
	defer pool.Close()
	_, e = pool.Exec(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, e)
	defer func() {
		_, err := pool.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		require.NoError(t, err)
	}()
	_, e = pool.Exec(ctx, "CREATE TABLE "+schema+".editorial_previews (LIKE public.editorial_previews INCLUDING ALL)")
	require.NoError(t, e)
	_, e = pool.Exec(ctx, "CREATE TRIGGER editorial_preview_progress AFTER INSERT OR UPDATE OF status,results ON "+schema+".editorial_previews FOR EACH ROW EXECUTE FUNCTION editorial_preview_changed()")
	require.NoError(t, e)
	dbc := &db.DatabaseConnection{Pool: pool}
	workerCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	defer func() { stop(); <-done }()
	go func() { defer close(done); RunEditorialPreviews(workerCtx, dbc) }()
	u := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	v := uuid.NewString()
	dir := t.TempDir()
	t.Setenv("SESSION_SECRET", uuid.NewString())
	t.Setenv("EXPORTS_DIR", dir)
	t.Setenv("DOWNLOADS_DIR", dir)
	require.NoError(t, os.Mkdir(filepath.Join(dir, v), 0700))
	file := filepath.Join(dir, v, v+".video.mp4")
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	b, e := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=160x90:r=5:d=320", "-f", "lavfi", "-i", "sine=frequency=700:duration=320", "-c:a", "aac", "-c:v", "mpeg4", file).CombinedOutput()
	require.NoError(t, e, string(b))
	_, e = pool.Exec(ctx, "insert into users(id,user_name,password,email,enabled,role) values($1,$2,'fixture',$3,true,'admin')", u, u.String(), u.String()+"@test.invalid")
	require.NoError(t, e)
	_, e = pool.Exec(ctx, "insert into videos(id,src,archived_by,title,video_path,duration_seconds) values($1,$2,$3,'Critical watch-along',$4,320)", v, "fixture:"+v, u, file)
	require.NoError(t, e)
	t.Run("external", func(t *testing.T) { exerciseEditorialHTTP(t, dbc, u) })
	client, e := LocalSession(ctx, dbc, u)
	require.NoError(t, e)
	defer client.Close()
	type M = map[string]any
	call := func(name string, args M) M {
		t.Helper()
		res, e := client.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
		require.NoError(t, e, name)
		require.NotEmpty(t, res.Content, name)
		txt := res.Content[0].(*mcpsdk.TextContent).Text
		require.False(t, res.IsError, "%s %s", name, txt)
		var m M
		require.NoError(t, json.Unmarshal([]byte(txt), &m), txt)
		return m
	}
	require.Equal(t, false, call("test_agent_connection", M{})["profile_write"])
	assignment := call("create_clipping_job", M{"video_id": v, "operation_key": "job"})
	require.Equal(t, "rewind-assistant", assignment["created_by"])
	job := assignment["id"]
	for i, format := range []string{"longform", "shortform"} {
		start := i * 180000000
		claim := call("claim_range", M{"video_id": v, "start": start / 1000000, "end": start/1000000 + 105, "owner": "rewind-assistant", "ttl": 60})
		require.Equal(t, true, claim["claimed"])
		c := M{"title": "An unexpected turn in the debate", "state": "selected", "format": format, "ranges": []M{{"video_id": v, "start_us": start, "end_us": start + 105000000, "claim_id": claim["claim_id"]}}}
		selection := call("save_clip_candidates", M{"job_id": job, "operation_key": format, "candidates": []M{c}})["items"].([]any)[0].(M)
		args := M{"job_id": job, "candidate_id": selection["id"], "expected_revision": selection["revision"], "operation_key": "assemble-" + format}
		assembled := call("create_project_from_candidate", args)
		pr := assembled["project_id"]
		require.NotEmpty(t, pr)
		require.Equal(t, "rewind-assistant", call("get_stitch_project", M{"project_id": pr})["created_by"])
		require.Equal(t, pr, call("create_project_from_candidate", args)["project_id"])
		call("validate_stitch_project", M{"job_id": job, "project_id": pr})
		rev := assembled["project_revision"]
		for _, op := range []string{"preview_project_contact_sheet", "get_review_audio_batch"} {
			result := call(op, M{"project_id": pr, "job_id": job, "operation_key": format + "-" + op, "expected_revision": rev, "ranges": []M{{"start_us": 5000000, "end_us": 6000000, "video_id": v}}})
			require.Equal(t, "queued", result["status"])
			deadline := time.Now().Add(90 * time.Second)
			for result["status"] == "queued" || result["status"] == "running" {
				if time.Now().After(deadline) {
					t.Fatalf("preview timed out: %v", result)
				}
				time.Sleep(200 * time.Millisecond)
				result = call("get_project_preview", M{"project_id": pr, "job_id": job, "task_id": result["task_id"]})
			}
			require.Equal(t, "complete", result["status"], "%s %v", op, result)
			require.Equal(t, 1.0, result["completed"])
			item := result["items"].([]any)[0].(M)
			if op == "get_review_audio_batch" {
				require.Equal(t, "unchecked", item["censor_timing"])
				require.Contains(t, item["warning"], "before export")
			}
			link, e := url.Parse(item["asset_url"].(string))
			require.NoError(t, e)
			key := strings.Split(link.Path, "/")[3]
			require.True(t, ValidStitchFrameSignature(key, link.Query().Get("exp"), link.Query().Get("sig"), time.Now()))
			content, mime, ok := stitch.ReadPreviewFile(key)
			require.True(t, ok)
			require.Greater(t, len(content), 1000)
			require.Equal(t, item["mime"], mime)
		}
		call("preview_title_cover_pair", M{"project_id": pr, "expected_revision": rev})
	}
	require.Len(t, call("get_clipping_job", M{"job_id": job})["projects"], 2)
	require.Len(t, call("get_clipping_job", M{"job_id": job, "options": M{"compact": false}})["tasks"], 7)
	require.Equal(t, 210e6, call("get_episode_coverage", M{"video_id": v, "job_id": job})["unique_us"])
	call("validate_clipping_job", M{"job_id": job})
}
