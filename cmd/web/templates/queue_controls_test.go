package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestQueueControlsAndRetryDiagnostics(t *testing.T) {
	retry := time.Now().Add(time.Hour)
	row := &db.ListRecentMLJobsRow{
		Kind: "diarize", Status: "waiting_model", Priority: 10,
		VideoTitle: "Saved video", Attempts: 70, AttemptCapCount: 4,
		FailureCount: 3, WaitReason: "runtime_down", ParkedByRuntime: "diarize",
		RetryAt: pgtype.Timestamptz{Time: retry, Valid: true},
	}
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"ml.max_attempts": 8})
	var out bytes.Buffer
	if err := MLJobsList([]*db.ListRecentMLJobsRow{row}, nil, "", false, nil).Render(ctx, &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`id="ml-pause-control"`, "/api/ml/jobs/pause?render=1",
		"Pause processing", "Resume processing", "/api/ml/jobs/clear?render=1",
		"Cancel all jobs", "claims 4/8", "70 lifetime attempts", "3 failures",
		"Runtime down", "parked by diarize", "next retry " + archiveTimeLabel(retry),
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestRuntimeBannerGroupsSharedRuntimeAndExplainsParkedJobs(t *testing.T) {
	stamp := pgtype.Timestamptz{Time: time.Date(2026, 10, 15, 18, 0, 0, 0, time.UTC), Valid: true}
	rows := []*db.MlRuntimeHealth{{Kind: "textcls", LastError: "textcls runtime is down: connection refused", DownSince: stamp, VerifiedAt: stamp}}
	var out bytes.Buffer
	if err := RuntimeHealthBanner(rows, map[string]int64{"textcls": 7}).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"textcls is down", "7 jobs parked", "down since", "last healthy", "connection refused"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, "sentiment is down") || strings.Contains(html, "toxicity is down") {
		t.Fatal("shared runtime was repeated")
	}
	if strings.Count(strings.Join(mlModelLines(nil, 4096, true), "\n"), "4096 MB") != 1 {
		t.Fatal("card memory was repeated as model allocations")
	}
}

func TestProcessingQueueKeepsWorkflowAndRetryProgressVisible(t *testing.T) {
	job := &db.ListRecentMLJobsRow{Kind: "align_words", Status: "queued", VideoTitle: "Example", Checkpoint: []byte(`{"next_cue":100,"cue_count":230,"unresolved_cues":1}`)}
	var out bytes.Buffer
	if err := MLJobsList([]*db.ListRecentMLJobsRow{job}, nil, "", false, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`aria-controls="ml-management"`, `aria-controls="ml-models"`, `data-bind="mlKind"`, `value="align_words"`, "Next cue 101 of 230", "1 unresolved cue", "Queued"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("processing queue missing %q", want)
		}
	}
	job.Status = "succeeded"
	if strings.Contains(mlJobListLine(job, time.Now()), "unresolved") {
		t.Fatal("a successful job still showed stale failures")
	}
}

func TestDownloadsSelectionResetsWhenChangingScope(t *testing.T) {
	var out bytes.Buffer
	if err := JobsContent(nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`>Downloads</h1>`, `data-on:input="$job_ids = []"`, `$jobsSelecting = false; $job_ids = []`, "Hide selected"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("downloads missing %q", want)
		}
	}
}
