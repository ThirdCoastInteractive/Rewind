package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

func TestYouTubeVisibilityAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name, want  string
		admin, owns bool
	}{
		{name: "administrator", admin: true, want: "allow"},
		{name: "owner of tracked upload", owns: true, want: "allow"},
		{name: "unrelated caller", want: "deny"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := "deny"
			if youtubeVisibilityAllowed(tc.admin, tc.owns) {
				got = "allow"
			}
			if got != tc.want {
				t.Fatalf("authorization %s, want %s", got, tc.want)
			}
		})
	}
}

func TestYouTubeCreateDeleteToolsRegisteredWithMutationAnnotations(t *testing.T) {
	srv := newServer(nil)
	tools := map[string]*mcpsdk.Tool{}
	forEachServerTool(srv, func(tool *mcpsdk.Tool, _ *mcpsdk.ToolHandler) { tools[tool.Name] = tool })
	for _, name := range []string{"create_youtube_playlist", "delete_youtube_video"} {
		if tools[name] == nil {
			t.Fatalf("tool %q was not registered", name)
		}
		if !strings.Contains(tools[name].Description, "Administrator only") && name == "delete_youtube_video" {
			t.Fatalf("delete description=%q", tools[name].Description)
		}
	}
	create := tools["create_youtube_playlist"]
	if create.Annotations == nil || create.Annotations.IdempotentHint {
		t.Fatalf("create annotations=%+v", create.Annotations)
	}
	deleteVideo := tools["delete_youtube_video"]
	if deleteVideo.Annotations == nil || deleteVideo.Annotations.DestructiveHint == nil || !*deleteVideo.Annotations.DestructiveHint || deleteVideo.Annotations.IdempotentHint {
		t.Fatalf("delete annotations=%+v", deleteVideo.Annotations)
	}
}

func TestYouTubePlaylistAndDeleteRequireAuthAndWriteScope(t *testing.T) {
	create := createYouTubePlaylistMCP(nil)
	deleteVideo := deleteYouTubeVideoMCP(nil)
	if _, _, err := create(context.Background(), nil, &createYouTubePlaylistArgs{Title: "list"}); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("create without authentication: %v", err)
	}
	if _, _, err := deleteVideo(context.Background(), nil, &deleteYouTubeVideoArgs{VideoID: "yt-video"}); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("delete without authentication: %v", err)
	}
	ctx := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Valid: true}, Scopes: []string{"mcp:read"}})
	if _, _, err := create(ctx, nil, &createYouTubePlaylistArgs{Title: "list"}); err == nil || !strings.Contains(err.Error(), "mcp:write scope required") {
		t.Fatalf("create without write scope: %v", err)
	}
	if _, _, err := deleteVideo(ctx, nil, &deleteYouTubeVideoArgs{VideoID: "yt-video"}); err == nil || !strings.Contains(err.Error(), "mcp:write scope required") {
		t.Fatalf("delete without write scope: %v", err)
	}
}
