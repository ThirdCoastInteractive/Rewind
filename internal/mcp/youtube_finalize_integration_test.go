//go:build integration

package mcp

import (
	"context"
	"testing"
)

func TestPublishFinalizationSurvivesClientDisconnect(t *testing.T) {
	ctx := context.Background()
	dbc, _, project, _ := stitchRenderWireTestDB(t, ctx)
	svc, channelID, err := calendarWithChannel(ctx, dbc, "")
	if err != nil {
		t.Fatal(err)
	}
	before, err := svc.Quota(ctx, channelID)
	if err != nil {
		t.Fatal(err)
	}
	// A past pinned plan must not hide a confirmed public upload.
	if _, err := dbc.Exec(ctx, "INSERT INTO calendar_items(channel_id,project_id,kind,title,status,publish_at,human_pinned_publish_at) VALUES($1,$2,'long','recovery','planned',now()-interval '1 day',now()-interval '1 day')", channelID, project); err != nil {
		t.Fatal(err)
	}
	disconnected, cancel := context.WithCancel(ctx)
	cancel()
	result := map[string]any{"published": true, "youtube_video_id": "new-video-id", "privacy": "public"}
	_, err = finishPublishQuota(disconnected, dbc, project.String(), false, result)
	if err != nil || result["warning"] != nil {
		t.Fatalf("finalization failed after disconnect: %v %v", result, err)
	}
	after, err := svc.Quota(ctx, channelID)
	if err != nil || after.UploadsToday != before.UploadsToday+1 {
		t.Fatalf("successful upload was not counted: %+v %v", after, err)
	}
	var videoID, status string
	if err := dbc.QueryRow(ctx, "SELECT youtube_video_id, status FROM calendar_items WHERE project_id=$1", project).Scan(&videoID, &status); err != nil {
		t.Fatal(err)
	}
	if videoID != "new-video-id" || status != "published" {
		t.Fatalf("calendar did not finalize: %s %s", videoID, status)
	}
}
