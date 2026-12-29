package templates

import (
	"bytes"
	"context"
	"github.com/a-h/templ"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestKickAssetJobOffersSourceRecovery(t *testing.T) {
	job := &db.DownloadJob{Kind: "assets", Status: db.JobStatusSucceeded, VideoID: db.OSSTenant(), URL: "https://kick.com/example/videos/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}
	for _, tc := range []struct {
		src                    string
		available, recoverable bool
	}{
		{job.URL, true, true},
		{job.URL, false, false},
		{"https://kick.com/example", true, false},
		{"https://example.com/other", true, false},
	} {
		job.URL = tc.src
		var out bytes.Buffer
		if err := JobDetailContent(job, nil, tc.available).Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "/api/videos/"+job.VideoID.String()+"/redownload?kick_vod=true") != tc.recoverable || strings.Contains(out.String(), "/retry?") {
			t.Errorf("unexpected recovery control for %q available=%v", tc.src, tc.available)
		}
	}
}

func TestDownloadRetryDoesNotShowStaleIngest(t *testing.T) {
	assets := &db.DownloadJob{Kind: "video", Refresh: true, VideoID: db.OSSTenant(), Status: db.JobStatusSucceeded}
	refresh := &db.DownloadJob{Kind: "video", Refresh: true, Attempts: 1, Status: db.JobStatusSucceeded}
	source := &db.DownloadJob{Kind: "video", ID: db.OSSTenant(), Status: db.JobStatusQueued}
	ingests := map[string][]*db.IngestJob{source.ID.String(): {{Status: db.JobStatusSucceeded}}}
	job, ingest, label, _ := videoArchiveStatus([]*db.DownloadJob{assets, refresh, source}, ingests)
	if downloadHistoryKind(assets) != "Media assets" || downloadHistoryKind(refresh) != "Metadata only" || job != source || ingest != nil || !strings.Contains(label, "queued") {
		t.Fatalf("incorrect retry state job=%+v ingest=%+v label=%q", job, ingest, label)
	}
}

func TestDownloadListHidesIneligibleRetries(t *testing.T) {
	for _, job := range []*db.DownloadJob{
		{Kind: "video", Refresh: true, VideoID: db.OSSTenant(), Status: db.JobStatusSucceeded},
		{Kind: "assets", Status: db.JobStatusFailed},
		{Kind: "video", Status: db.JobStatusCancelled},
	} {
		var out bytes.Buffer
		if err := DownloadJobCard(job, 1).Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "/retry?") {
			t.Errorf("unexpected retry for %+v", job)
		}
	}
}

func TestKickRefreshSeparatesMediaRecoveryFromMetadata(t *testing.T) {
	job := &db.DownloadJob{Kind: "video", Refresh: true, Attempts: 1, Status: db.JobStatusSucceeded, VideoID: db.OSSTenant(), URL: "https://kick.com/example/videos/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}
	var out bytes.Buffer
	if err := JobDetailContent(job, nil, true).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Recover Kick recording", "Refresh metadata", "kick_vod=true"} {
		if !strings.Contains(out.String(), text) {
			t.Errorf("missing %q", text)
		}
	}
	if strings.Contains(out.String(), "Re-run download") {
		t.Error("metadata job must not promise a media download")
	}
}

func TestOriginalKickChannelJobRecoversLinkedRecording(t *testing.T) {
	job := &db.DownloadJob{Kind: "video", Status: db.JobStatusSucceeded, VideoID: db.OSSTenant(), URL: "https://kick.com/example"}
	for _, component := range []templ.Component{JobDetailContent(job, nil, true), DownloadJobCard(job, 1)} {
		var out bytes.Buffer
		if err := component.Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "Recover Kick recording") || strings.Contains(out.String(), "/retry?") {
			t.Fatalf("wrong action for a linked Kick channel job")
		}
	}
}
