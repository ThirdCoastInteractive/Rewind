package exportq

import (
	"strings"
	"testing"
	"time"
)

func TestSnapshotWindowLimit(t *testing.T) {
	if windowLimit(nil, "queued") != 50 {
		t.Fatal("nil limits should default to 50")
	}
	if windowLimit(map[string]int{}, "ready") != 50 {
		t.Fatal("missing status should default to 50")
	}
	if windowLimit(map[string]int{"queued": 0}, "queued") != 0 {
		t.Fatal("explicit zero should return no rows")
	}
	if windowLimit(map[string]int{"queued": -3}, "queued") != 50 {
		t.Fatal("negative limit should default to 50")
	}
	if windowLimit(map[string]int{"error": 9000}, "error") != 2000 {
		t.Fatal("limit should clamp to 2000")
	}
	if windowLimit(map[string]int{"cancelled": 2}, "cancelled") != 2 {
		t.Fatal("loaded window should be kept")
	}
}

func TestProgressKeyTracksProgressStageStatusAndSection(t *testing.T) {
	job := Job{ID: "job", Status: "processing", Stage: "rendering", Progress: 10, Title: "keep", Priority: 100}
	first := JobProgressKey(job)
	job.Title = "changed"
	job.Priority = 1
	if JobProgressKey(job) != first {
		t.Fatal("unrelated fields changed the progress key")
	}
	job.Progress = 11
	if JobProgressKey(job) == first {
		t.Fatal("progress did not change the key")
	}
	job.Progress = 10
	job.Stage = "audio"
	if JobProgressKey(job) == first {
		t.Fatal("stage did not change the key")
	}
	job.Stage = "rendering"
	job.Status = "ready"
	if JobProgressKey(job) == first || JobSection(job.Status) == JobSection("processing") {
		t.Fatal("status or section did not change the key")
	}
	if JobSection("error") != "failed" || JobSection("cancelled") != "failed" {
		t.Fatal("failed statuses should share a section")
	}
	if JobProgressKey(Job{Status: "error", Stage: "mix"}) == JobProgressKey(Job{Status: "cancelled", Stage: "mix"}) {
		t.Fatal("status should still differ when the section is shared")
	}
}

func TestSnapshotTotalsKeepLaneAndStatus(t *testing.T) {
	got := rollupTotals(map[string]map[string]int64{
		"exports": {"queued": 2, "processing": 1},
		"frames":  {"queued": 4},
	})
	if got["exports"]["queued"] != 2 || got["exports"]["all"] != 3 {
		t.Fatalf("exports totals = %v", got["exports"])
	}
	if got["frames"]["queued"] != 4 || got["frames"]["processing"] != 0 {
		t.Fatalf("frames totals = %v", got["frames"])
	}
	if got["all"]["queued"] != 6 || got["all"]["processing"] != 1 || got["all"]["all"] != 7 {
		t.Fatalf("all totals = %v", got["all"])
	}
}

func TestSnapshotSQLReadsQueueOnce(t *testing.T) {
	if strings.Count(snapshotSQL, "FROM stitch_jobs") != 1 {
		t.Fatalf("stitch_jobs scans = %d", strings.Count(snapshotSQL, "FROM stitch_jobs"))
	}
	if strings.Contains(snapshotSQL, "document_snapshot") || strings.Contains(snapshotSQL, "stitch_export_is_short") || strings.Contains(snapshotSQL, "jsonb_array_elements") {
		t.Fatal("snapshot must read stored queue columns, not job documents")
	}
	for _, want := range []string{
		"row_number()",
		"PARTITION BY status",
		"PARTITION BY status, in_page",
		"export_queue_control",
		"j.created_by = $8",
		"poster_path",
		"progress_pct",
		"progress_out_us",
		"progress_speed",
		"last_progress_at",
		"loudness_lufs",
		"last_error",
		"stitch_job_events",
		"NULLS LAST",
		"AS MATERIALIZED",
	} {
		if !strings.Contains(snapshotSQL, want) {
			t.Fatalf("snapshot SQL missing %s", want)
		}
	}
}

func TestSnapshotTimeParsesPostgresJSON(t *testing.T) {
	for _, text := range []string{"2026-10-16T15:04:05.123456+00:00", "2026-10-16 15:04:05.123456+00"} {
		got, err := parseSnapshotTime(text)
		if err != nil {
			t.Fatalf("parse %q: %v", text, err)
		}
		if got.UTC().Format(time.RFC3339) != "2026-10-16T15:04:05Z" {
			t.Fatalf("parse %q = %s", text, got)
		}
	}
}
