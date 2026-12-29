package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestWikiToolsRegistered(t *testing.T) {
	ctx := context.Background()
	srv := newServer(nil)
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	descs := map[string]string{}
	for _, tool := range listed.Tools {
		names[tool.Name] = true
		descs[tool.Name] = tool.Description
	}
	for _, name := range []string{"wiki_search", "wiki_get", "wiki_pages_for", "wiki_put", "wiki_history", "wiki_diff", "list_topic_windows", "wiki_list", "wiki_bulk_status", "wiki_moment_move", "wiki_moment_keep"} {
		if !names[name] {
			t.Fatalf("missing %s", name)
		}
	}
	if !strings.Contains(descs["wiki_put"], "rewind://video/") || !strings.Contains(descs["wiki_put"], "rewind://clip/") {
		t.Fatalf("wiki_put should document inline media, got %q", descs["wiki_put"])
	}
	if strings.Contains(descs["wiki_get"], "include_archived") || !strings.Contains(descs["wiki_get"], "archived") {
		t.Fatalf("wiki_get should refuse archived pages, got %q", descs["wiki_get"])
	}
}

func TestLiveMCPToolAllowlist(t *testing.T) {
	srv := newServer(nil)
	srv.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "future_global_tool"}, func(context.Context, *mcpsdk.CallToolRequest, *struct{}) (*mcpsdk.CallToolResult, any, error) {
		return jsonResult(map[string]any{"ok": true})
	})
	ctx := context.Background()
	a, b := mcpsdk.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	listed, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range listed.Tools {
		names[tool.Name] = true
	}
	for _, name := range []string{"wiki_search", "wiki_list", "list_show_notes", "stitch_inspect", "whoami", "get_clipping_workflow", "find_clip_candidates", "create_clip", "create_stitch_project"} {
		if !names[name] {
			t.Fatalf("allowed Live tool missing: %s", name)
		}
	}
	for _, name := range []string{"get_related", "search_library", "index_url", "get_osint_workflow", "future_global_tool", "inspect_censor_lexicon", "update_censor_lexicon", "find_silences", "snap_cut", "get_audio_peaks", "find_loud_moments", "get_speaker_turns", "list_speaker_tags", "list_creator_speakers", "publish_stitch_youtube", "get_sound_events", "enqueue_sound_events", "enqueue_speaker_turns", "list_stitch_projects", "stitch_export_batch", "stitch_list_exports", "wiki_delete", "archive_stitch_projects", "delete_stitch_render_job", "delete_ml_job", "list_new_videos", "get_video_readiness", "list_events", "update_creator_analysis", "create_webhook", "create_grok_bot_webhook", "list_webhooks", "update_webhook", "delete_webhook", "test_webhook", "list_webhook_deliveries", "redeliver_webhook", "set_youtube_credentials", "youtube_credential_status", "publish_export_to_youtube", "get_audio_events", "batch_export"} {
		if names[name] {
			t.Fatalf("unscoped Live tool still exposed: %s", name)
		}
	}
	if _, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "future_global_tool", Arguments: map[string]any{}}); err == nil {
		t.Fatal("unscoped tool call was not rejected")
	}
}

func TestWikiPutRequiresWrite(t *testing.T) {
	fn := wikiPutMCP()
	if _, _, err := fn(context.Background(), nil, &wikiPutArgs{
		Tree: "creator", Slug: "ben-avery", Title: "Ben", Body: "x", Summary: "init",
	}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("expected write scope error, got %v", err)
	}
	ctx := withToken(context.Background(), &db.APIToken{Name: "fixture", Scopes: []string{"mcp:read"}})
	if _, _, err := fn(ctx, nil, &wikiPutArgs{
		Tree: "creator", Slug: "ben-avery", Title: "Ben", Body: "x", Summary: "init",
	}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("expected write scope error, got %v", err)
	}
}

func TestWikiGetArchivedHidesBody(t *testing.T) {
	prev := wikiStore
	t.Cleanup(func() { wikiStore = prev })
	const body = "SECRET-BODY"
	SetWikiStore(archiveWikiStore{page: &WikiPage{
		Tree: "topic", Slug: "x", Title: "X", Body: body, Status: "archived", Revision: 2,
	}})
	ctx := context.Background()
	res, _, err := wikiGetMCP(nil)(ctx, nil, &wikiGetArgs{Tree: "topic", Slug: "x"})
	if err == nil || !strings.Contains(err.Error(), "archived") || strings.Contains(err.Error(), body) {
		t.Fatalf("err=%v res=%v", err, res)
	}
	if res != nil {
		t.Fatal("archived get returned a body")
	}
	res, _, err = wikiHistoryMCP()(ctx, nil, &wikiHistoryArgs{Tree: "topic", Slug: "x"})
	if err == nil || !strings.Contains(err.Error(), "archived") || strings.Contains(err.Error(), body) || res != nil {
		t.Fatalf("history err=%v res=%v", err, res)
	}
	res, _, err = wikiDiffMCP()(ctx, nil, &wikiDiffArgs{Tree: "topic", Slug: "x", FromRev: 1, ToRev: 2})
	if err == nil || !strings.Contains(err.Error(), "archived") || strings.Contains(err.Error(), body) || res != nil {
		t.Fatalf("diff err=%v res=%v", err, res)
	}

	res, _, err = wikiPagesForMCP()(ctx, nil, &wikiPagesForArgs{CreatorID: "00000000-0000-0000-0000-000000000001"})
	if err != nil {
		t.Fatal(err)
	}
	pages := wikiToolJSON(t, res)
	raw, err := json.Marshal(pages)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), body) || strings.Contains(string(raw), `"slug":"x"`) {
		t.Fatalf("pages_for returned the archived page: %s", raw)
	}
	if !strings.Contains(string(raw), "visible") {
		t.Fatalf("pages_for dropped the live page: %s", raw)
	}

	res, _, err = wikiSearchMCP()(ctx, nil, &wikiSearchArgs{Query: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	found := wikiToolJSON(t, res)
	raw, err = json.Marshal(found)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), body) {
		t.Fatalf("search returned the archived body: %s", raw)
	}
	if !strings.Contains(string(raw), "visible") {
		t.Fatalf("search dropped the live page: %s", raw)
	}
}

func TestPageJSONOmitsDeleted(t *testing.T) {
	out := pageJSON(&WikiPage{Tree: "topic", Slug: "x", Status: "archived", Body: "b"})
	if _, ok := out["deleted"]; ok || out["status"] != "archived" {
		t.Fatal(out)
	}
	live := pageJSON(&WikiPage{Status: "real", Body: "b"})
	if _, ok := live["deleted"]; ok || live["status"] != "real" {
		t.Fatal(live)
	}
}

type archiveWikiStore struct {
	page *WikiPage
}

func (s archiveWikiStore) Search(context.Context, string, string, pgtype.UUID) ([]WikiSearchHit, error) {
	if s.page == nil {
		return nil, nil
	}
	return []WikiSearchHit{
		{WikiPage: *s.page},
		{WikiPage: WikiPage{Tree: "topic", Slug: "live", Title: "Live", Body: "visible", Status: "real"}},
	}, nil
}

func (s archiveWikiStore) Get(context.Context, string, string) (*WikiPage, error) {
	return s.page, nil
}

func (s archiveWikiStore) PagesFor(context.Context, pgtype.UUID, pgtype.UUID) ([]WikiPage, error) {
	if s.page == nil {
		return nil, nil
	}
	return []WikiPage{
		*s.page,
		{Tree: "topic", Slug: "live", Title: "Live", Body: "visible", Status: "real"},
	}, nil
}

func (s archiveWikiStore) Put(context.Context, WikiPutInput) (*WikiPage, error) {
	return nil, nil
}

func (s archiveWikiStore) History(context.Context, string, string) ([]WikiRevision, error) {
	if s.page == nil {
		return nil, nil
	}
	return []WikiRevision{{Tree: s.page.Tree, Slug: s.page.Slug, Revision: s.page.Revision, Diff: s.page.Body}}, nil
}

func (s archiveWikiStore) Diff(context.Context, string, string, int32, int32) (string, error) {
	if s.page == nil {
		return "", nil
	}
	return s.page.Body, nil
}

func TestWikiPutRequiresSummary(t *testing.T) {
	fn := wikiPutMCP()
	ctx := withToken(context.Background(), &db.APIToken{Name: "fixture", Scopes: []string{"mcp:write"}})
	if _, _, err := fn(ctx, nil, &wikiPutArgs{
		Tree: "creator", Slug: "ben-avery", Title: "Ben", Body: "x", Summary: "  ",
	}); err == nil || !strings.Contains(err.Error(), "summary is required") {
		t.Fatalf("expected summary error, got %v", err)
	}
}
