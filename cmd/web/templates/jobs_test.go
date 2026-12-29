package templates

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestMLJobWaitLabelExplainsStoppedPrerequisites(t *testing.T) {
	if got := mlJobWaitLabel("context_windows", "dependency:audio_events", ""); got != "Waiting for sound events. A sound-event job that failed on one unusable cue is queued again. A cancelled sound-event job stays cancelled" {
		t.Fatalf("dependency label = %q", got)
	}
	if got := mlJobWaitLabel("context_windows", "cancelled:diarize", ""); got != "Waiting because speakers were cancelled. Queue that step again on purpose to continue. A cancelled job stays cancelled" {
		t.Fatalf("cancelled label = %q", got)
	}
	if got := mlJobWaitLabel("context_windows", "missing_file:transcribe", ""); got != "The video file is missing, so captions cannot run. Restore the file to continue. A deleted video stays deleted" {
		t.Fatalf("missing file label = %q", got)
	}
	if got := mlJobWaitLabel("context_windows", "coverage_low:transcribe", ""); got != "Captions cover too little of the file, so this stays waiting. Store a fuller transcript to continue" {
		t.Fatalf("coverage label = %q", got)
	}
	if got := mlJobWaitLabel("context_windows", "dependency:voice_match", ""); !strings.Contains(got, "Context does not wait on voice match") {
		t.Fatalf("voice match label = %q", got)
	}
	if got := mlJobWaitLabel("refine_boundaries", "dependency:voice_match", ""); got != "Waiting for voice match" {
		t.Fatalf("later voice match label = %q", got)
	}
}

func TestMLJobListPercent(t *testing.T) {
	if got := mlJobPercent(300, 3600); got != 8 {
		t.Fatalf("percent = %d, want 8", got)
	}
	if got := mlJobPercent(-10, 3600); got != 0 {
		t.Fatalf("negative percent = %d, want 0", got)
	}
	if got := mlJobPercent(4000, 3600); got != 100 {
		t.Fatalf("over percent = %d, want 100", got)
	}

	dur := int32(3600)
	job := &db.ListRecentMLJobsRow{
		Checkpoint:      []byte(`{"message":"Captions 0–300 of 3600","slice_start":0,"slice_end":300,"device":"cuda","rtf":0.5}`),
		DurationSeconds: &dur,
	}
	got, ok := mlListJobPercent(job)
	if !ok || got != 8 {
		t.Fatalf("row percent = %d ok=%v, want 8", got, ok)
	}

	job.Checkpoint = []byte(`{"message":"Captions 0–300 of 3600","slice_start":0}`)
	if _, ok := mlListJobPercent(job); ok {
		t.Fatal("missing slice_end returned a percent")
	}
	job.Checkpoint = []byte(`{"message":"yield"}`)
	if _, ok := mlListJobPercent(job); ok {
		t.Fatal("checkpoint without slice_end returned a percent")
	}

	zero := int32(0)
	job.Checkpoint = []byte(`{"slice_end":300}`)
	job.DurationSeconds = &zero
	if _, ok := mlListJobPercent(job); ok {
		t.Fatal("zero duration returned a percent")
	}
	job.DurationSeconds = nil
	if _, ok := mlListJobPercent(job); ok {
		t.Fatal("missing duration returned a percent")
	}

	now := time.Date(2026, 10, 14, 15, 4, 0, 0, time.UTC)
	job.DurationSeconds = &dur
	job.Checkpoint = []byte(`{"message":"Captions 0–300 of 3600","slice_start":0,"slice_end":300}`)
	job.CreatedAt = pgtype.Timestamptz{Time: now.Add(-4 * time.Minute), Valid: true}
	job.UpdatedAt = pgtype.Timestamptz{Time: now, Valid: true}
	stamp := archiveTimeLabel(now)
	if line := mlJobListLine(job, now); line != "8% · 4m · "+stamp+" · Captions 0–300 of 3600" {
		t.Fatalf("line = %q", line)
	}

	job.Checkpoint = []byte(`{"message":"yield reason"}`)
	job.CreatedAt = pgtype.Timestamptz{Time: now.Add(-45 * time.Second), Valid: true}
	if line := mlJobListLine(job, now); line != "45s · "+stamp+" · yield reason" {
		t.Fatalf("short age line = %q", line)
	}
	if got := mlJobAgeLabel(now.Add(-90*time.Second), now); got != "1m" {
		t.Fatalf("90s age = %q, want 1m", got)
	}
}
