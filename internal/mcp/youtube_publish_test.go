package mcp

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestPublishStitchYouTubeNotConfigured(t *testing.T) {
	t.Setenv("YOUTUBE_REFRESH_TOKEN", "")
	if os.Getenv("YOUTUBE_REFRESH_TOKEN") != "" || youtubeCredentialConfigured() {
		t.Fatal("expected no YouTube credential")
	}
	dir := t.TempDir()
	output := filepath.Join(dir, "episode.mp4")
	if err := os.WriteFile(output, []byte("fake-render"), 0o644); err != nil {
		t.Fatal(err)
	}
	override := "Override List"
	thumb := filepath.Join(dir, "thumb.jpg")
	publishAt := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second).Format(time.RFC3339)
	chapters, err := json.Marshal([]stitch.YouTubeChapter{
		{Title: "Later", StartSeconds: 30},
		{Title: "Start", StartSeconds: 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	in, err := youtubePublishInputFrom(&db.GetStitchYouTubePackagingRow{
		Title:           "  Evening  ",
		Description:     " hello ",
		Tags:            []string{"News", " news ", ""},
		YoutubeChapters: chapters,
		YoutubePlaylist: "Project Playlist",
	}, output, string(db.ExportStatusReady), &publishStitchYouTubeArgs{
		PublishAt:     publishAt,
		Playlist:      &override,
		ThumbnailPath: thumb,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := assembleYouTubePublish(in)
	if err != nil {
		t.Fatal(err)
	}
	if got["error"] != "youtube_not_configured" || got["published"] != false {
		t.Fatalf("result=%v", got)
	}
	if !strings.Contains(got["message"].(string), "not live") {
		t.Fatalf("message=%v", got["message"])
	}
	if got["sidecar_path"] != youtubeSidecarPath(output) {
		t.Fatalf("sidecar=%v", got["sidecar_path"])
	}
	if _, err := os.Stat(got["sidecar_path"].(string)); err == nil {
		t.Fatal("sidecar file should not be required")
	}
	meta := got["metadata"].(youtubeUploadMetadata)
	if meta.Title != "Evening" || meta.Description != "hello" || meta.Playlist != "Override List" {
		t.Fatalf("metadata=%+v", meta)
	}
	if len(meta.Tags) != 1 || meta.Tags[0] != "News" {
		t.Fatalf("tags=%v", meta.Tags)
	}
	if len(meta.Chapters) != 2 || meta.Chapters[0].Title != "Start" || meta.Chapters[0].StartSeconds != 0 || meta.Chapters[1].Title != "Later" {
		t.Fatalf("chapters=%+v", meta.Chapters)
	}
	if meta.PublishAt != publishAt || meta.ThumbnailPath != thumb {
		t.Fatalf("schedule=%+v", meta)
	}
}

func TestPublishStitchYouTubeDescriptionAndTagsOverride(t *testing.T) {
	description := "  Uploaded description  "
	tags := []string{"Shorts"}
	in, err := youtubePublishInputFrom(&db.GetStitchYouTubePackagingRow{
		Title:       "Show",
		Description: "stored description",
		Tags:        []string{"stored"},
	}, "episode.mp4", "ready", &publishStitchYouTubeArgs{Description: &description, Tags: &tags})
	if err != nil {
		t.Fatal(err)
	}
	if in.Description != "Uploaded description" || len(in.Tags) != 1 || in.Tags[0] != "Shorts" {
		t.Fatalf("override = %+v", in)
	}
	kept, err := youtubePublishInputFrom(&db.GetStitchYouTubePackagingRow{
		Title: "Show", Description: "stored description", Tags: []string{"stored"},
	}, "episode.mp4", "ready", &publishStitchYouTubeArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if kept.Description != "stored description" || len(kept.Tags) != 1 || kept.Tags[0] != "stored" {
		t.Fatalf("stored metadata = %+v", kept)
	}
	long := strings.Repeat("a", 5001)
	if _, err = youtubePublishInputFrom(&db.GetStitchYouTubePackagingRow{Title: "Show"}, "episode.mp4", "ready", &publishStitchYouTubeArgs{Description: &long}); err == nil || !strings.Contains(err.Error(), "5000") {
		t.Fatalf("long description err=%v", err)
	}
}

func TestPublishStitchYouTubeDefaultsAndMissingFile(t *testing.T) {
	t.Setenv("YOUTUBE_REFRESH_TOKEN", "")
	missing := filepath.Join(t.TempDir(), "missing.mp4")
	in, err := youtubePublishInputFrom(&db.GetStitchYouTubePackagingRow{
		Title:           "Show",
		YoutubePlaylist: "Project Playlist",
		YoutubeChapters: []byte("null"),
	}, missing, "ready", &publishStitchYouTubeArgs{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := assembleYouTubePublish(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["sidecar_path"]; ok {
		t.Fatalf("sidecar present for missing output: %v", got["sidecar_path"])
	}
	meta := got["metadata"].(youtubeUploadMetadata)
	if meta.Playlist != "Project Playlist" || meta.Title != "Show" || len(meta.Tags) != 0 || len(meta.Chapters) != 0 {
		t.Fatalf("metadata=%+v", meta)
	}
	if meta.PublishAt != "" || meta.ThumbnailPath != "" {
		t.Fatalf("optional fields set: %+v", meta)
	}
}

func TestPublishStitchYouTubeNotReady(t *testing.T) {
	_, err := assembleYouTubePublish(youtubePublishInput{Status: string(db.ExportStatusProcessing), OutputPath: filepath.Join(t.TempDir(), "episode.mp4"), Title: "T"})
	if err == nil || !strings.Contains(err.Error(), "render is not ready") {
		t.Fatal(err)
	}
	_, err = assembleYouTubePublish(youtubePublishInput{Status: "ready", OutputPath: "  ", Title: "T"})
	if err == nil || !strings.Contains(err.Error(), "render is not ready") {
		t.Fatal(err)
	}
}

func TestPublishStitchYouTubeVisibilityOptions(t *testing.T) {
	output := filepath.Join(t.TempDir(), "episode.mp4")
	if err := os.WriteFile(output, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, privacy := range []string{"private", "unlisted", "public", "scheduled"} {
		publishAt := ""
		if privacy == "scheduled" {
			publishAt = time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
		}
		got, err := assembleYouTubePublish(youtubePublishInput{Title: "T", OutputPath: output, Status: "ready", Privacy: privacy, PublishAt: publishAt})
		if err != nil {
			t.Fatalf("visibility %s: %v", privacy, err)
		}
		meta := got["metadata"].(youtubeUploadMetadata)
		if meta.Privacy != privacy {
			t.Fatalf("visibility %s stored metadata privacy %q", privacy, meta.Privacy)
		}
		if privacy == "scheduled" && meta.PublishAt == "" {
			t.Fatal("scheduled visibility lost its publish time")
		}
	}
	if _, err := assembleYouTubePublish(youtubePublishInput{Title: "T", OutputPath: output, Status: "ready", Privacy: "public", PublishAt: time.Now().UTC().Add(time.Hour).Format(time.RFC3339)}); err == nil {
		t.Fatal("public visibility accepted publish_at")
	}
}

func TestPublishStitchYouTubeNotifySubscribersMetadata(t *testing.T) {
	output := filepath.Join(t.TempDir(), "episode.mp4")
	if err := os.WriteFile(output, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args *publishStitchYouTubeArgs
		want bool
	}{
		{name: "omitted defaults off"},
		{name: "explicit false", args: &publishStitchYouTubeArgs{NotifySubscribers: false}},
		{name: "explicit true", args: &publishStitchYouTubeArgs{NotifySubscribers: true}, want: true},
	} {
		in, err := youtubePublishInputFrom(&db.GetStitchYouTubePackagingRow{Title: "T"}, output, "ready", tc.args)
		if err != nil {
			t.Fatal(err)
		}
		got, err := assembleYouTubePublish(in)
		if err != nil {
			t.Fatal(err)
		}
		meta := got["metadata"].(youtubeUploadMetadata)
		if meta.NotifySubscribers != tc.want {
			t.Errorf("%s metadata notify_subscribers=%v, want %v", tc.name, meta.NotifySubscribers, tc.want)
		}
		encoded, err := json.Marshal(meta)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(encoded), `"notify_subscribers":`) {
			t.Errorf("%s metadata omitted notify_subscribers: %s", tc.name, encoded)
		}
	}
}

func TestPublishStitchYouTubeRejectsBadScheduleAndChapters(t *testing.T) {
	_, err := assembleYouTubePublish(youtubePublishInput{Status: "ready", OutputPath: "episode.mp4", PublishAt: "tomorrow"})
	if err == nil || !strings.Contains(err.Error(), "RFC3339") {
		t.Fatal(err)
	}
	_, err = youtubePublishInputFrom(&db.GetStitchYouTubePackagingRow{YoutubeChapters: []byte("{")}, "episode.mp4", "ready", nil)
	if err == nil || !strings.Contains(err.Error(), "chapters") {
		t.Fatal(err)
	}
	in, err := youtubePublishInputFrom(&db.GetStitchYouTubePackagingRow{
		Title:           "T",
		YoutubeChapters: []byte(`[{"title":"Late","start_seconds":4}]`),
	}, "episode.mp4", "ready", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = assembleYouTubePublish(in); err == nil || !strings.Contains(err.Error(), "start at 0") {
		t.Fatal(err)
	}
}

func TestPublishStitchYouTubeRequiresWrite(t *testing.T) {
	fn := publishStitchYouTubeMCP(nil)
	project := uuid.NewString()
	job := uuid.NewString()
	if _, _, err := fn(context.Background(), nil, &publishStitchYouTubeArgs{ProjectID: project, JobID: job}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("missing token: %v", err)
	}
	readOnly := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:read"}})
	if _, _, err := fn(readOnly, nil, &publishStitchYouTubeArgs{ProjectID: project, JobID: job}); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("read-only: %v", err)
	}
	write := withToken(context.Background(), &db.APIToken{UserID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Scopes: []string{"mcp:write"}})
	if _, _, err := fn(write, nil, &publishStitchYouTubeArgs{ProjectID: "nope", JobID: job}); err == nil || !strings.Contains(err.Error(), "invalid project_id") {
		t.Fatalf("project id: %v", err)
	}
	if _, _, err := fn(write, nil, &publishStitchYouTubeArgs{ProjectID: project, JobID: job, PublishAt: "tomorrow"}); err == nil || !strings.Contains(err.Error(), "RFC3339") {
		t.Fatalf("publish_at: %v", err)
	}
	if _, _, err := fn(write, nil, &publishStitchYouTubeArgs{ProjectID: project, JobID: job}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("nil db: %v", err)
	}
}

func TestPublishStitchYouTubeRegistered(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerStitchEditorRenderTools(srv, nil)
	names := listedToolDescriptions(t, srv)
	desc := names["publish_stitch_youtube"]
	if !strings.Contains(desc, "mcp:write") || !strings.Contains(desc, "shared YouTube upload tracker") || !strings.Contains(desc, "list_not_uploaded") || !strings.Contains(desc, "public") || !strings.Contains(desc, "scheduled") || !strings.Contains(desc, "marked uncensored") {
		t.Fatalf("description=%q", desc)
	}
	live := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	registerStitchEditorRenderTools(live, nil)
	live.AddReceivingMiddleware(liveMCPAllowlistMiddleware(liveMCPToolAllowlist()))
	if _, ok := listedToolDescriptions(t, live)["publish_stitch_youtube"]; ok {
		t.Fatal("live catalog exposed publish_stitch_youtube")
	}
}

func TestPublishStitchYouTubeIgnoresEnvToken(t *testing.T) {
	t.Setenv("YOUTUBE_REFRESH_TOKEN", "not-a-client")
	if youtubeCredentialConfigured() {
		t.Fatal("env token is not a YouTube client")
	}
	output := filepath.Join(t.TempDir(), "episode.mp4")
	if err := os.WriteFile(output, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := assembleYouTubePublish(youtubePublishInput{Title: "T", OutputPath: output, Status: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	if got["error"] != "youtube_not_configured" || got["published"] != false {
		t.Fatalf("result=%v", got)
	}
}

func TestPublishStitchYouTubeShortsGuardUsesProbedDisplayMedia(t *testing.T) {
	probe := func(width, height int, duration float64, stream map[string]any) *ffmpeg.ProbeResult {
		return &ffmpeg.ProbeResult{Width: width, Height: height, Duration: duration, RawJSON: map[string]any{
			"streams": []any{stream},
		}}
	}
	video := map[string]any{"codec_type": "video", "sample_aspect_ratio": "1:1"}
	if err := validateYouTubeShortsProbe(probe(1920, 1080, 180, video)); err == nil || !strings.Contains(err.Error(), "landscape") || !strings.Contains(err.Error(), "crop") {
		t.Fatalf("landscape render error=%v", err)
	}
	rotated := map[string]any{
		"codec_type": "video", "sample_aspect_ratio": "1:1",
		"side_data_list": []any{map[string]any{"rotation": -90.0}},
	}
	if err := validateYouTubeShortsProbe(probe(1920, 1080, 180, rotated)); err != nil {
		t.Fatalf("portrait display rotation rejected: %v", err)
	}
	wideSAR := map[string]any{"codec_type": "video", "sample_aspect_ratio": "16:15"}
	if err := validateYouTubeShortsProbe(probe(720, 576, 60, wideSAR)); err == nil || !strings.Contains(err.Error(), "landscape") {
		t.Fatalf("landscape sample aspect ratio error=%v", err)
	}
	narrowSAR := map[string]any{"codec_type": "video", "sample_aspect_ratio": "12:16"}
	if err := validateYouTubeShortsProbe(probe(720, 576, 60, narrowSAR)); err != nil {
		t.Fatalf("portrait sample aspect ratio rejected: %v", err)
	}
	if err := validateYouTubeShortsProbe(probe(1080, 1920, 180, video)); err != nil {
		t.Fatalf("180 second Short rejected: %v", err)
	}
	if err := validateYouTubeShortsProbe(probe(1080, 1080, 60, video)); err != nil {
		t.Fatalf("square Short rejected: %v", err)
	}
	badSAR := map[string]any{"codec_type": "video", "sample_aspect_ratio": "NaN:1"}
	if err := validateYouTubeShortsProbe(probe(1080, 1920, 60, badSAR)); err == nil || !strings.Contains(err.Error(), "aspect ratio") {
		t.Fatalf("malformed sample aspect ratio error=%v", err)
	}
	badRotation := map[string]any{
		"codec_type": "video", "sample_aspect_ratio": "1:1",
		"side_data_list": []any{map[string]any{"rotation": 45.0}},
	}
	if err := validateYouTubeShortsProbe(probe(1920, 1080, 60, badRotation)); err == nil || !strings.Contains(err.Error(), "unsupported video rotation") {
		t.Fatalf("unsupported rotation error=%v", err)
	}
	if err := validateYouTubeShortsProbe(probe(1080, 1920, 180.01, video)); err == nil || !strings.Contains(err.Error(), "180 seconds") {
		t.Fatalf("long Short error=%v", err)
	}
	if err := validateYouTubeShortsProbe(probe(1080, 1920, math.Inf(1), video)); err == nil || !strings.Contains(err.Error(), "finite") {
		t.Fatalf("non-finite duration error=%v", err)
	}
	if err := validateYouTubeShortsProbe(probe(1080, 1920, 0, video)); err == nil || !strings.Contains(err.Error(), "duration") {
		t.Fatalf("unknown duration error=%v", err)
	}
}

func TestPublishStitchYouTubeShortsIntentIsExplicit(t *testing.T) {
	for _, tc := range []struct {
		name string
		args *publishStitchYouTubeArgs
		want bool
	}{
		{name: "normal upload defaults to full video"},
		{name: "Shorts intent", args: &publishStitchYouTubeArgs{Shorts: true}, want: true},
	} {
		in, err := youtubePublishInputFrom(&db.GetStitchYouTubePackagingRow{Title: "T"}, "episode.mp4", "ready", tc.args)
		if err != nil {
			t.Fatal(err)
		}
		got, err := assembleYouTubePublish(in)
		if err != nil {
			t.Fatal(err)
		}
		meta := got["metadata"].(youtubeUploadMetadata)
		if meta.Shorts != tc.want {
			t.Errorf("%s shorts=%v, want %v", tc.name, meta.Shorts, tc.want)
		}
	}
}
