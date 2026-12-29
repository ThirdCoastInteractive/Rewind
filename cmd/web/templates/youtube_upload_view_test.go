package templates

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestYouTubeUploadBadgeShowsConfirmedDetailsAndDeletedFile(t *testing.T) {
	scheduled := time.Date(2026, time.October, 20, 15, 0, 0, 0, time.UTC)
	uploaded := scheduled.Add(-time.Hour)
	deleted := scheduled.Add(time.Minute)
	upload := YouTubeUploadView{
		Kind: "stitch", ExportID: "export-1", Status: "uploaded", VideoID: "video_12345", Privacy: "private",
		ScheduledAt: &scheduled, UploadedAt: &uploaded, FileDeletedAt: &deleted,
	}
	var out bytes.Buffer
	if err := YouTubeUploadBadge(upload).Render(t.Context(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Uploaded", "youtube.com/watch?v=video_12345", "studio.youtube.com/video/video_12345/edit", "Edit in YouTube Studio", "private", "Scheduled", "Uploaded", "Export file deleted after confirmed upload"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("badge missing %q: %s", want, out.String())
		}
	}
}

func TestYouTubeUploadViewDoesNotTreatMissingOrUnknownAsConfirmed(t *testing.T) {
	for _, upload := range []YouTubeUploadView{{}, {Status: "unknown"}, {Status: "uploaded"}, {Status: "uploaded", VideoID: "invalid"}} {
		if upload.Confirmed() {
			t.Fatalf("%+v unexpectedly confirmed", upload)
		}
		if upload.YouTubeURL() != "" {
			t.Fatalf("%+v unexpectedly has a YouTube URL", upload)
		}
		if upload.StudioURL() != "" {
			t.Fatalf("%+v unexpectedly has a Studio URL", upload)
		}
	}
	if got := (YouTubeUploadView{Status: "unknown"}).Label(); got != "Upload status unknown" {
		t.Fatalf("unknown upload label = %q", got)
	}
}

func TestYouTubeUploadBadgeLabelsDeletedWithoutWatchLink(t *testing.T) {
	upload := YouTubeUploadView{Kind: "clip", ExportID: "export-1", Status: "deleted", VideoID: "video_12345"}
	if upload.Confirmed() || upload.YouTubeURL() != "" {
		t.Fatalf("deleted upload still appears available: %+v", upload)
	}
	var out bytes.Buffer
	if err := YouTubeUploadBadge(upload).Render(t.Context(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Deleted from YouTube") || strings.Contains(out.String(), "youtube.com/watch") {
		t.Fatalf("deleted badge is misleading: %s", out.String())
	}
}
