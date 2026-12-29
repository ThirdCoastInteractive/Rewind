package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/exportq"
)

func TestExportsDoneCardIsACompactRow(t *testing.T) {
	duration := 468.0
	lufs := -13.7
	project := "project-1"
	job := exportq.Job{
		ID:              "job-1",
		Title:           "Ethan Klein's H3 Hiatus Explained (Part 1) | Kino Casino",
		ProjectID:       &project,
		DurationSeconds: &duration,
		SizeBytes:       180000000,
		LoudnessLUFS:    &lufs,
		PosterURL:       "/posters/job-1.jpg",
		AssetURL:        "/exports/job-1.mp4",
	}
	upload := YouTubeUploadView{Kind: "stitch", ExportID: job.ID, Status: "uploaded", VideoID: "abcdefghijk", Privacy: "private"}

	var buf bytes.Buffer
	if err := ExportsDoneCard(job, upload, nil).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, forbidden := range []string{"data-exports-preview", "data-exports-video", "<video", "aspect-[9/16]", "ghost-btn-sm"} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("done card still contains %q:\n%s", forbidden, html)
		}
	}
	for _, label := range []string{"Open project", "Download", "Delete", "Publish", "File available", "btn-secondary btn-sm"} {
		if !strings.Contains(html, label) {
			t.Fatalf("done card missing %q:\n%s", label, html)
		}
	}
	if !strings.Contains(html, `href="/stitch/project-1#youtube"`) {
		t.Fatalf("publish link missing:\n%s", html)
	}
	var uploadForm bytes.Buffer
	if err := ExportsDoneCard(job, upload, []ExportYouTubeAccount{{ID: "acct", Label: "Rewind"}}).Render(context.Background(), &uploadForm); err != nil {
		t.Fatal(err)
	}
	form := uploadForm.String()
	if strings.Contains(form, "allow_uncensored") {
		t.Fatal("queue exposes a per-upload censor bypass")
	}

	job.AssetURL = ""
	buf.Reset()
	if err := ExportsDoneCard(job, upload, nil).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	missing := buf.String()
	if strings.Contains(missing, "Download") || !strings.Contains(missing, "File unavailable") {
		t.Fatalf("missing file should hide download and say unavailable:\n%s", missing)
	}
}

func TestExportsCensorBadgeWhileRetrying(t *testing.T) {
	for _, status := range []string{"queued", "processing"} {
		job := exportq.Job{Kind: "export", Status: status, CensorResult: &exportq.CensorResult{Status: "disabled"}}
		if exportCensorStatus(job) != "pending" || exportCensorLabel(job) != "Censor: pending" || exportJobNeedsCensorReexport(job) {
			t.Fatalf("reused result leaked into the %s export", status)
		}
	}
}

func TestExportsWarnAboutIncompleteCensorTiming(t *testing.T) {
	job := exportq.Job{Kind: "export", Status: "ready", CensorResult: &exportq.CensorResult{
		Status: "incomplete", WordsFlagged: 2, WordsAligned: 1,
	}}
	if !strings.Contains(exportCensorLabel(job), "Review audio") || !strings.Contains(exportCensorSummary(job), "still be audible") || !exportJobNeedsCensorReexport(job) {
		t.Fatal("incomplete censor timing needs a visible warning and re-export option")
	}
}
