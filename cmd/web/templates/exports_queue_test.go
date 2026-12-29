package templates

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/exportq"
)

func TestExportsQueueRendersCountersNotLiterals(t *testing.T) {
	view := ExportsQueueView{
		Username: "tester",
		Lane:     "exports",
		Status:   "all",
		Result: exportq.ListResult{Totals: exportq.Totals{
			"exports": {"queued": 2, "processing": 1, "ready": 4, "error": 1},
			"frames":  {"queued": 3},
		}},
		Queue: exportq.QueueState{
			Concurrency:   2,
			ProcessingIDs: []string{"job-1"},
			Lanes: map[string]exportq.LaneCounts{
				"exports": {Queued: 2, Processing: 1},
				"frames":  {Queued: 3},
			},
		},
	}
	fixturePath := os.Getenv("REWIND_EXPORTS_QUEUE_FIXTURE")
	if fixturePath != "" {
		projectID := "fixture-project"
		deletedAt := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
		createdAt := deletedAt.Add(-time.Hour)
		view.Result.Jobs = []exportq.Job{
			{ID: "fixture-processing", Title: "Rendering the long portrait teaser preview for the project launch", ProjectID: &projectID, ProjectTitle: "Fixture project", Kind: "export", Status: "processing", Stage: "Rendering preview", Progress: 42, CreatedAt: createdAt},
			{ID: "fixture-queued-one", Title: "Queued portrait teaser with a deliberately long project title", ProjectID: &projectID, ProjectTitle: "Fixture project", Kind: "export", Status: "queued", Position: 1, CreatedAt: createdAt},
			{ID: "fixture-queued-two", Title: "Second queued export waiting for its render slot", ProjectID: &projectID, ProjectTitle: "Fixture project", Kind: "export", Status: "queued", Position: 2, CreatedAt: createdAt},
			{ID: "fixture-deleted-upload", Title: "Uploaded export with local file removed", ProjectID: &projectID, ProjectTitle: "Fixture project", Kind: "export", Status: "ready", CreatedAt: createdAt, AssetURL: "/exports/deleted.mp4"},
			{ID: "fixture-uploading-missing", Title: "Upload in progress, local file unavailable", ProjectID: &projectID, ProjectTitle: "Fixture project", Kind: "export", Status: "ready", CreatedAt: createdAt},
			{ID: "fixture-available-failed-upload", Title: "Local export available, upload failed", ProjectID: &projectID, ProjectTitle: "Fixture project", Kind: "export", Status: "ready", CreatedAt: createdAt, AssetURL: "/exports/available.mp4"},
			{ID: "fixture-ready-two", Title: "Completed export with an especially long title that should wrap across a few lines", ProjectID: &projectID, ProjectTitle: "Fixture project", Kind: "export", Status: "ready", CreatedAt: createdAt, AssetURL: "/exports/ready-two.mp4"},
			{ID: "fixture-failed", Title: "Failed export render", ProjectID: &projectID, ProjectTitle: "Fixture project", Kind: "export", Status: "error", Error: "The fixture failed before completion.", CreatedAt: createdAt},
		}
		view.Uploads = map[string]YouTubeUploadView{
			"fixture-deleted-upload":          {Kind: "stitch", ExportID: "fixture-deleted-upload", Status: "uploaded", VideoID: "abc123def45", FileDeletedAt: &deletedAt},
			"fixture-uploading-missing":       {Kind: "stitch", ExportID: "fixture-uploading-missing", Status: "uploading"},
			"fixture-available-failed-upload": {Kind: "stitch", ExportID: "fixture-available-failed-upload", Status: "failed"},
		}
	}
	var out bytes.Buffer
	if err := ExportsQueue(view).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if fixturePath != "" {
		if err := os.WriteFile(fixturePath, []byte(html), 0o600); err != nil {
			t.Fatalf("write exports queue browser fixture: %v", err)
		}
	}
	if strings.Contains(html, "@ExportsCounter") || strings.Contains(html, "queueCount(") {
		t.Fatalf("counter call rendered as text: %s", html)
	}
	for _, want := range []string{
		`id="exports-count-lane-exports"`,
		`id="exports-count-lane-frames"`,
		`id="exports-count-tab-processing"`,
		`id="exports-count-tab-ready"`,
		`id="exports-count-section-processing"`,
		`id="exports-count-section-queued"`,
		`id="exports-count-active"`,
		`id="exports-worker-toggle"`,
		`data-on:click="$exportsWorkerAction = &#39;toggle&#39;; $paused = el.dataset.paused !== &#39;true&#39;`,
		`data-paused="false"`,
		`data-indicator:_exports-worker-pending`,
		`data-attr:disabled="$_exportsWorkerPending"`,
		"Pause worker",
		">3</span>",
		`>Exports <span id="exports-count-lane-exports"`,
		`>Frames <span id="exports-count-lane-frames"`,
		`id="exports-count-active" class="">1</span> active`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, `data-indicator:exports-worker-action`) || strings.Contains(html, `$exportsPaused =`) {
		t.Fatal("worker pending indicator must not overwrite the request action signal")
	}
	for _, glued := range []string{
		">Exports<span",
		">Frames<span",
		">1</span>active",
		">1</span>renders",
		">2</span>exports",
		">3</span>frames",
	} {
		if strings.Contains(html, glued) {
			t.Errorf("counter glued to label %q", glued)
		}
	}
	var status bytes.Buffer
	if err := ExportsWorkerStatus(view.Queue).Render(context.Background(), &status); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status.String(), `id="exports-count-active" class="">1</span> active`) {
		t.Errorf("worker status fragment missing spaced active count: %s", status.String())
	}
}

func TestExportsShowsOneProcessingCardAndOneTitle(t *testing.T) {
	job := exportq.Job{ID: "render-a", Title: "Portrait teaser", ProjectTitle: " portrait teaser ", Status: "processing", Orientation: "portrait"}
	view := ExportsQueueView{
		Lane: "exports", Result: exportq.ListResult{Jobs: []exportq.Job{job}},
		Queue: exportq.QueueState{ProcessingIDs: []string{job.ID}},
	}
	var out bytes.Buffer
	if err := ExportsViewFragment(view).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if strings.Count(html, `data-job-id="render-a"`) != 1 || strings.Count(strings.ToLower(html), "portrait teaser") != 1 {
		t.Fatal("processing render or title appears more than once")
	}
	job.ProjectTitle = "Interview cut"
	if got := queueJobMetadata(job); got != "Interview cut · portrait" {
		t.Errorf("distinct project metadata = %q", got)
	}
}

func TestExportsViewFragmentCarriesSelectedTabs(t *testing.T) {
	view := ExportsQueueView{Board: "history", Lane: "frames"}
	var out bytes.Buffer
	if err := ExportsViewFragment(view).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	viewAt := strings.Index(html, `id="exports-view"`)
	laneAt := strings.Index(html, `id="exports-lane"`)
	tabsAt := strings.Index(html, `id="exports-tabs"`)
	if viewAt < 0 || laneAt < viewAt || tabsAt < viewAt {
		t.Fatal("lane and board tabs must render inside the view fragment")
	}
	frames := anchorOpening(html, `exports-count-lane-frames`)
	history := anchorOpening(html, `exports-count-tab-ready`)
	queue := anchorOpening(html, `exports-count-tab-processing`)
	exports := anchorOpening(html, `exports-count-lane-exports`)
	if !strings.Contains(frames, "border-white") || strings.Contains(frames, "border-transparent") {
		t.Fatalf("frames lane was not selected: %s", frames)
	}
	if !strings.Contains(history, "border-white") || strings.Contains(history, "border-transparent") {
		t.Fatalf("history board was not selected: %s", history)
	}
	if !strings.Contains(queue, "border-transparent") {
		t.Fatalf("queue board stayed selected: %s", queue)
	}
	if !strings.Contains(exports, "border-transparent") {
		t.Fatalf("exports lane stayed selected: %s", exports)
	}
}

func anchorOpening(html, href string) string {
	i := strings.Index(html, href)
	if i < 0 {
		return ""
	}
	start := strings.LastIndex(html[:i], "<a ")
	end := strings.Index(html[i:], ">")
	if start < 0 || end < 0 {
		return ""
	}
	return html[start : i+end]
}

func TestExportFileAvailabilityRequiresAssetAndNotDeleted(t *testing.T) {
	if exportFileAvailable(exportq.Job{AssetURL: ""}, YouTubeUploadView{}) {
		t.Fatal("missing asset must not be presented as available")
	}
	deletedAt := time.Now()
	if exportFileAvailable(exportq.Job{AssetURL: "/exports/file.mp4"}, YouTubeUploadView{FileDeletedAt: &deletedAt}) {
		t.Fatal("deleted file must not be presented as available")
	}
	if !exportFileAvailable(exportq.Job{AssetURL: "/exports/file.mp4"}, YouTubeUploadView{}) {
		t.Fatal("stored non-deleted asset should be available")
	}
}
