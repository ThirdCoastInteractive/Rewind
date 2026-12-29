package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestAssetJobShowsFailureAndNoDownloadRetry(t *testing.T) {
	message := "seek sprite missing"
	job := &db.DownloadJob{Kind: "assets", Status: db.JobStatusFailed, LastError: &message}
	var out bytes.Buffer
	if err := JobDetailContent(job, nil, false).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, required := range []string{"Asset regeneration", "failed", "seek sprite missing", "JOB ID"} {
		if !strings.Contains(html, required) {
			t.Fatalf("missing %q", required)
		}
	}
	for _, forbidden := range []string{"Retry download", "Re-run download", "Cancel Job", "YT-DLP OUTPUT", `id="logs-container"`} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("misleading asset control %q", forbidden)
		}
	}
}

func TestDownloadDetailShowsPlaybackAssetFailure(t *testing.T) {
	scope, message := "all", "this video is scheduled for deletion"
	job := &db.DownloadJob{Kind: "video", Status: db.JobStatusSucceeded, VideoID: db.OSSTenant()}
	stages := []*db.ListDownloadJobStagesRow{{AssetScope: &scope, Status: db.JobStatusFailed, LastError: &message}}
	var out bytes.Buffer
	if err := JobDetailContent(job, stages, false).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, required := range []string{"Playback assets", message, "unavailable in the archive"} {
		if !strings.Contains(html, required) {
			t.Fatalf("missing %q", required)
		}
	}
	for _, forbidden := range []string{"View Archived Video", "Retry download", "Re-run download"} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("unexpected action %q", forbidden)
		}
	}
	out.Reset()
	if err := JobDetailContent(job, stages, true).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "force=true") {
		t.Fatal("re-running a completed download must set force")
	}
}
