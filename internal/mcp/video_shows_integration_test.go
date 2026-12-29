//go:build integration

package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestVideoShowMCPToolsAndEffectiveListing(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	newID := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	tenant, owner, channel, show, other, manualVideo, fallbackVideo, bulkVideo := newID(), newID(), newID(), newID(), newID(), newID(), newID(), newID()
	for _, id := range []pgtype.UUID{show, other} {
		if _, err := pool.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,$2)`, id, "fixture-show-"+id.String()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,uploader,creator_id) VALUES($1,'integration',$2,'Ben Avery Fixture',$3)`, channel, channel.String(), show); err != nil {
		t.Fatal(err)
	}
	insertVideo := func(id pgtype.UUID, title string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,duration_seconds,channel_row_id,tenant_id) VALUES($1,$2,$3,$4,120,$5,$6)`, id, "video-shows-mcp-"+id.String(), owner, title, channel, tenant); err != nil {
			t.Fatal(err)
		}
	}
	insertVideo(manualVideo, "manually linked episode")
	insertVideo(fallbackVideo, "channel fallback episode")
	insertVideo(bulkVideo, "Ben Avery - 211: Episode title")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM videos WHERE id=ANY($1::uuid[])`, []pgtype.UUID{manualVideo, fallbackVideo, bulkVideo})
		_, _ = pool.Exec(context.Background(), `DELETE FROM channels WHERE id=$1`, channel)
		_, _ = pool.Exec(context.Background(), `DELETE FROM creators WHERE id=ANY($1::uuid[])`, []pgtype.UUID{show, other})
	})
	ctx = withToken(ctx, &db.APIToken{UserID: owner, Scopes: []string{"mcp:read", "mcp:write"}})
	ctx = plugin.WithTenantScope(ctx, tenant.String(), true)
	decode := func(res *mcpsdk.CallToolResult, _ any, err error) map[string]any {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if res == nil || len(res.Content) == 0 {
			t.Fatalf("empty result: %#v", res)
		}
		content, ok := res.Content[0].(*mcpsdk.TextContent)
		if !ok {
			t.Fatalf("content type %#v", res.Content[0])
		}
		var value map[string]any
		if err := json.Unmarshal([]byte(content.Text), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	preview := decode(linkVideoShow(dbc)(ctx, nil, &linkVideoShowArgs{VideoID: manualVideo.String(), ShowCreatorID: show.String(), EpisodeNumber: int32Ptr(209), DryRun: true}))
	if preview["dry_run"] != true {
		t.Fatalf("link preview=%v", preview)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM video_shows WHERE video_id=$1`, manualVideo).Scan(&count); err != nil || count != 0 {
		t.Fatalf("dry-run rows=%d err=%v", count, err)
	}
	decode(linkVideoShow(dbc)(ctx, nil, &linkVideoShowArgs{VideoID: manualVideo.String(), ShowCreatorID: show.String(), EpisodeNumber: int32Ptr(209)}))
	video := decode(getVideo(dbc)(ctx, nil, &idArgs{ID: manualVideo.String()}))
	shows := video["shows"].([]any)
	if len(shows) != 1 {
		t.Fatalf("get_video shows=%v", shows)
	}
	shown := shows[0].(map[string]any)
	if shown["source"] != "manual" || shown["episode_number"] != float64(209) {
		t.Fatalf("get_video show=%v", shown)
	}
	listed := decode(listShowVideos(dbc)(ctx, nil, &listShowVideosArgs{ShowCreatorID: show.String(), Page: 1, Limit: 20}))
	entries := listed["videos"].([]any)
	if len(entries) != 3 {
		t.Fatalf("show videos=%v", entries)
	}
	links := map[string]bool{}
	for _, raw := range entries {
		row := raw.(map[string]any)
		links[row["id"].(string)] = true
		if row["id"] == manualVideo.String() && row["link"] != "manual" {
			t.Fatalf("manual result=%v", row)
		}
		if row["id"] == fallbackVideo.String() && row["link"] != "channel" {
			t.Fatalf("fallback result=%v", row)
		}
	}
	explicitOnly := decode(listShowVideos(dbc)(ctx, nil, &listShowVideosArgs{ShowCreatorID: show.String(), IncludeChannel: videoShowsBoolPtr(false), Page: 1, Limit: 20}))
	if explicitOnly["total"] != float64(1) {
		t.Fatalf("explicit-only listing=%v", explicitOnly)
	}
	// Existing personal/admin tokens may be unscoped. The handler derives the
	// tenant from the resolved video instead of requiring a guessed default.
	unscoped := withToken(context.Background(), tokenFrom(ctx))
	decode(linkVideoShow(dbc)(unscoped, nil, &linkVideoShowArgs{VideoID: manualVideo.String(), ShowCreatorID: show.String(), EpisodeNumber: int32Ptr(209)}))
	bulk := decode(linkShowVideosByTitle(dbc)(ctx, nil, &bulkShowVideosArgs{ShowCreatorID: show.String(), ChannelID: channel.String(), TitleRegex: `^Ben Avery - (\d+):`, DryRun: true}))
	if bulk["match_count"] != float64(1) {
		t.Fatalf("bulk dry-run=%v", bulk)
	}
	matches := bulk["matches"].([]any)
	if matches[0].(map[string]any)["episode_number"] != float64(211) {
		t.Fatalf("bulk episode=%v", matches[0])
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM video_shows WHERE video_id=$1`, bulkVideo).Scan(&count); err != nil || count != 0 {
		t.Fatalf("bulk dry-run rows=%d err=%v", count, err)
	}
	decode(linkShowVideosByTitle(dbc)(ctx, nil, &bulkShowVideosArgs{ShowCreatorID: show.String(), ChannelID: channel.String(), TitleRegex: `^Ben Avery - (\d+):`}))
	if err := pool.QueryRow(ctx, `SELECT episode_number FROM video_shows WHERE video_id=$1`, bulkVideo).Scan(&count); err != nil || count != 211 {
		t.Fatalf("bulk episode stored=%d err=%v", count, err)
	}
	// A second title pass must not erase curation or attach another show.
	confidence := float32(.84)
	decode(linkVideoShow(dbc)(ctx, nil, &linkVideoShowArgs{VideoID: bulkVideo.String(), ShowCreatorID: show.String(), EpisodeNumber: int32Ptr(19), EpisodeDate: "2024-01-02", Confidence: &confidence}))
	for _, target := range []pgtype.UUID{show, other} {
		for _, dryRun := range []bool{true, false} {
			out := decode(linkShowVideosByTitle(dbc)(ctx, nil, &bulkShowVideosArgs{ShowCreatorID: target.String(), ChannelID: channel.String(), TitleRegex: `^Ben Avery - (\d+):`, Source: "auto", DryRun: dryRun}))
			match := out["matches"].([]any)[0].(map[string]any)
			if out["match_count"] != float64(1) || out["change_count"] != float64(0) {
				t.Fatalf("curated classification: %v", out)
			}
			if target == show && (match["action"] != "already_linked" || match["episode_number"] != float64(19)) {
				t.Fatalf("already linked preview: %v", match)
			}
			if target == other && (match["action"] != "other_show" || match["episode_number"] != nil) {
				t.Fatalf("other show preview: %v", match)
			}
		}
	}
	var preserved bool
	if err := pool.QueryRow(ctx, `SELECT count(*)=1 AND bool_and(show_creator_id=$2 AND source='manual' AND episode_number=19 AND episode_date='2024-01-02' AND confidence=$3 AND created_by=$4) FROM video_shows WHERE video_id=$1`, bulkVideo, show, confidence, owner.String()).Scan(&preserved); err != nil || !preserved {
		t.Fatalf("curated metadata changed: preserved=%v err=%v", preserved, err)
	}
	// The editor can curate a video while someone is viewing the dry run.
	request := &bulkShowVideosArgs{ShowCreatorID: show.String(), ChannelID: channel.String(), TitleRegex: "^channel fallback", DryRun: true}
	if got := decode(linkShowVideosByTitle(dbc)(ctx, nil, request)); got["change_count"] != float64(1) {
		t.Fatalf("fallback preview: %v", got)
	}
	decode(linkVideoShow(dbc)(ctx, nil, &linkVideoShowArgs{VideoID: fallbackVideo.String(), ShowCreatorID: other.String()}))
	request.DryRun = false
	if got := decode(linkShowVideosByTitle(dbc)(ctx, nil, request)); got["change_count"] != float64(0) || got["matches"].([]any)[0].(map[string]any)["action"] != "other_show" {
		t.Fatalf("apply used stale preview: %v", got)
	}
	if _, _, err := linkVideoShow(dbc)(plugin.WithTenantScope(ctx, newID().String(), true), nil, &linkVideoShowArgs{VideoID: manualVideo.String(), ShowCreatorID: other.String()}); err == nil {
		t.Fatal("cross-tenant video link unexpectedly succeeded")
	}
	decode(unlinkVideoShow(dbc)(ctx, nil, &unlinkVideoShowArgs{VideoID: manualVideo.String(), ShowCreatorID: show.String(), DryRun: true}))
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM video_shows WHERE video_id=$1`, manualVideo).Scan(&count); err != nil || count != 1 {
		t.Fatalf("unlink dry-run changed rows=%d err=%v", count, err)
	}
	decode(unlinkVideoShow(dbc)(ctx, nil, &unlinkVideoShowArgs{VideoID: manualVideo.String(), ShowCreatorID: show.String()}))
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM video_shows WHERE video_id=$1`, manualVideo).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unlink rows=%d err=%v", count, err)
	}
}

func int32Ptr(v int32) *int32        { return &v }
func videoShowsBoolPtr(v bool) *bool { return &v }
