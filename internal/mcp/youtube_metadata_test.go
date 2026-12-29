package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestYouTubeMetadataToolsRegisteredAndHiddenOnLive(t *testing.T) {
	names := listedToolDescriptions(t, newServer(nil))
	for _, name := range []string{"update_youtube_video", "set_youtube_thumbnail", "upload_youtube_captions", "post_youtube_comment", "reply_youtube_comment"} {
		desc := names[name]
		if !strings.Contains(desc, "mcp:write") || !strings.Contains(desc, "Administrator only") {
			t.Fatalf("%s description=%q", name, desc)
		}
	}
	if !strings.Contains(names["update_youtube_video"], "omitted fields stay") || !strings.Contains(names["update_youtube_video"], "end screens") {
		t.Fatal(names["update_youtube_video"])
	}
	if !strings.Contains(names["upload_youtube_captions"], "srt") || !strings.Contains(names["list_youtube_comments"], "Read-only") || !strings.Contains(names["post_youtube_comment"], "pinning") {
		t.Fatalf("captions=%q comments=%q", names["upload_youtube_captions"], names["post_youtube_comment"])
	}
	if !strings.Contains(names["publish_stitch_youtube"], "5000") || !strings.Contains(names["publish_export_to_youtube"], "thumbnail_id") {
		t.Fatalf("publish descriptions stitch=%q export=%q", names["publish_stitch_youtube"], names["publish_export_to_youtube"])
	}
	srv := newServer(nil)
	srv.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	live := listedToolDescriptions(t, srv)
	for _, name := range []string{"update_youtube_video", "set_youtube_thumbnail", "upload_youtube_captions", "post_youtube_comment", "list_youtube_comments", "reply_youtube_comment"} {
		if _, ok := live[name]; ok {
			t.Fatalf("live catalog exposed %s", name)
		}
	}
}

func TestYouTubeMetadataToolsRequireAdminWrite(t *testing.T) {
	update := updateYouTubeVideoMCP(nil)
	thumb := setYouTubeThumbnailMCP(nil)
	captions := uploadYouTubeCaptionsMCP(nil)
	post := postYouTubeCommentMCP(nil)
	list := listYouTubeCommentsMCP(nil)
	reply := replyYouTubeCommentMCP(nil)
	if _, _, err := update(context.Background(), nil, &updateYouTubeVideoArgs{VideoID: "yt"}); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("update auth: %v", err)
	}
	ctx := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Valid: true}, Scopes: []string{"mcp:read"}})
	if _, _, err := thumb(ctx, nil, &setYouTubeThumbnailArgs{VideoID: "yt", ThumbnailPath: "cover.jpg"}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("thumbnail scope: %v", err)
	}
	if _, _, err := captions(ctx, nil, &uploadYouTubeCaptionsArgs{VideoID: "yt", RewindVideoID: "video"}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("captions scope: %v", err)
	}
	if _, _, err := post(ctx, nil, &postYouTubeCommentArgs{VideoID: "yt", Text: "hi"}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("comment scope: %v", err)
	}
	if _, _, err := reply(ctx, nil, &replyYouTubeCommentArgs{ParentID: "comment", Text: "hi"}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("reply scope: %v", err)
	}
	if _, _, err := list(context.Background(), nil, &listYouTubeCommentsArgs{VideoID: "yt"}); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("list auth: %v", err)
	}
}
