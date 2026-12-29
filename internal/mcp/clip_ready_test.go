package mcp

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestClipReadyToolsRegisteredAndHiddenOnLive(t *testing.T) {
	names := listedToolDescriptions(t, newServer(nil))
	for _, name := range []string{"list_new_videos", "list_ready_episodes", "get_video_readiness", "list_events"} {
		desc, ok := names[name]
		if !ok {
			t.Fatalf("missing %s", name)
		}
		if !strings.Contains(desc, "Read-only") || !strings.Contains(desc, "ready_for_clipping") && name != "list_events" && name != "list_ready_episodes" {
			t.Fatalf("%s description %q", name, desc)
		}
	}
	if desc, ok := names["list_events"]; !ok || !strings.Contains(desc, "video.ready_for_clipping") || !strings.Contains(desc, "episode.ready") {
		t.Fatalf("list_events description %q", desc)
	}
	if desc, ok := names["update_creator_analysis"]; !ok || !strings.Contains(desc, "mcp:write") || !strings.Contains(desc, "Administrator") {
		t.Fatalf("update description %q", desc)
	}
	srv := newServer(nil)
	srv.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	live := listedToolDescriptions(t, srv)
	for _, name := range []string{"list_new_videos", "list_ready_episodes", "get_video_readiness", "list_events", "update_creator_analysis"} {
		if _, ok := live[name]; ok {
			t.Fatalf("Live catalog exposed %s", name)
		}
	}
}

func TestUpdateCreatorAnalysisRequiresWrite(t *testing.T) {
	fn := updateCreatorAnalysis(nil)
	if _, _, err := fn(context.Background(), nil, &updateCreatorAnalysisArgs{CreatorID: "00000000-0000-0000-0000-000000000001", AutoAnalyze: boolPtr(true)}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("expected mcp:write, got %v", err)
	}
	ctx := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:read"}})
	if _, _, err := fn(ctx, nil, &updateCreatorAnalysisArgs{CreatorID: "00000000-0000-0000-0000-000000000001", AutoAnalyze: boolPtr(true)}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("read token: %v", err)
	}
}

func boolPtr(v bool) *bool { return &v }

func TestListNewVideosSchema(t *testing.T) {
	desc := listedToolDescriptions(t, newServer(nil))["list_new_videos"]
	for _, want := range []string{"cursor", "next_cursor", "total", "500", "creator_id", "show", "ready_for_clipping", "Read-only"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("missing %q in %q", want, desc)
		}
	}
	ready := listedToolDescriptions(t, newServer(nil))["get_video_readiness"]
	if !strings.Contains(ready, "speakers") || !strings.Contains(ready, "Read-only") {
		t.Fatalf("readiness description %q", ready)
	}
}

func TestListReadyEpisodesValidatesSinceAndDatabase(t *testing.T) {
	fn := listReadyEpisodes(nil)
	if _, _, err := fn(context.Background(), nil, nil); err == nil || !strings.Contains(err.Error(), "since is required") {
		t.Fatalf("missing since: %v", err)
	}
	if _, _, err := fn(context.Background(), nil, &listReadyEpisodesArgs{Since: "2026-10-19T00:00:00Z"}); err == nil || !strings.Contains(err.Error(), "database is required") {
		t.Fatalf("missing database: %v", err)
	}
}

func TestListNewVideosPayload(t *testing.T) {
	page := newVideosPayload(nil, "", 120)
	if page["total"] != 120 || page["next_cursor"] != nil || page["videos"] == nil {
		t.Fatalf("%+v", page)
	}
	if _, ok := page["videos"].([]interface{}); ok {
		t.Fatal("videos must stay a typed slice")
	}
	next := newVideosPayload(nil, "abc", 120)
	if next["next_cursor"] != "abc" || next["total"] != 120 {
		t.Fatalf("%+v", next)
	}
}

func TestSpeakerReadinessStaysOnGetVideoReadiness(t *testing.T) {
	var fn func(context.Context, *db.Queries, pgtype.UUID) map[string]any = SpeakerReadiness
	if fn == nil {
		t.Fatal("SpeakerReadiness missing")
	}
	got := fn(context.Background(), nil, pgtype.UUID{})
	for _, key := range []string{"status", "job_id", "error", "failed_at"} {
		if _, ok := got[key]; !ok {
			t.Fatalf("missing %s in %+v", key, got)
		}
	}
	body, err := os.ReadFile("clip_ready.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	if !strings.Contains(src, "SpeakerReadiness(") || !strings.Contains(src, `json:"speakers"`) {
		t.Fatal("get_video_readiness dropped speakers")
	}
}
