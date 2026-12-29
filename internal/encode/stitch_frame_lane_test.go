package encode

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestStitchFrameWorkerDoesNotUseExportGate(t *testing.T) {
	full := exportClaimGate{Concurrency: 2, Processing: 2, Index: 0}
	if stitchExportClaimAllowed(full) {
		t.Fatal("export claim proceeded when processing filled concurrency")
	}
	if stitchExportClaimAllowed(exportClaimGate{Paused: true, Concurrency: 4, Processing: 0}) {
		t.Fatal("paused export gate claimed")
	}

	worker := sqlBetween(readStitchSource(t, "stitch.go"), "func stitchFrameWorker(", "func stitchJobFromFrameClaim")
	if worker == "" || !strings.Contains(worker, "FindAndLockPendingStitchFrameJob") || !strings.Contains(worker, "processStitch(") {
		t.Fatal(worker)
	}
	if strings.Contains(worker, "stitchExportMayClaim") || strings.Contains(worker, "stitchExportClaimAllowed") || strings.Contains(worker, "processing.encoder_workers") {
		t.Fatal("frame worker consults the export gate")
	}
	if strings.Contains(worker, "processStitchBodyWithFrame") {
		t.Fatal("frame worker forked the stitch body")
	}
	gate := strings.Index(worker, "processing.frame_workers")
	claim := strings.Index(worker, "FindAndLockPendingStitchFrameJob")
	if gate < 0 || claim < 0 || gate > claim {
		t.Fatal("frame worker gate must run before the claim")
	}

	// A full export lane refuses stitchExportClaimAllowed. The frame worker never
	// calls it, so that refusal does not stop a frame claim.
	if strings.Contains(worker, "exportQueueGateSQL") {
		t.Fatal("frame worker reads the export gate SQL")
	}
}

func TestFindAndLockPendingStitchFrameJobOrdersByCreatedAt(t *testing.T) {
	for _, path := range []string{
		filepath.Join("..", "db", "sql", "queries", "stitch_queries.sql"),
		filepath.Join("..", "db", "stitch_queries.sql_gen.go"),
	} {
		claim := querySection(t, path, "FindAndLockPendingStitchFrameJob", "-- name:")
		if !strings.Contains(claim, "FOR UPDATE SKIP LOCKED") {
			t.Fatalf("%s missing row lock:\n%s", path, claim)
		}
		if strings.Contains(claim, "export_queue_control") || strings.Contains(claim, "paused") {
			t.Fatalf("%s consults the export gate:\n%s", path, claim)
		}
		if strings.Contains(claim, "priority") || strings.Contains(claim, "is_short") || strings.Contains(claim, "queue_pos") {
			t.Fatalf("%s is not age order:\n%s", path, claim)
		}
		if !strings.Contains(claim, "status = 'queued'") || !strings.Contains(claim, "status <> 'cancelled'") {
			t.Fatalf("%s dropped the cancelled guard:\n%s", path, claim)
		}
		if !strings.Contains(claim, "COALESCE(render_kind, 'export') <> 'export'") {
			t.Fatalf("%s claims exports:\n%s", path, claim)
		}
		if !strings.Contains(claim, "locked_at IS NULL") || !strings.Contains(claim, "INTERVAL '10 minutes'") {
			t.Fatalf("%s lock predicate drifted:\n%s", path, claim)
		}
		created := strings.Index(claim, "created_at ASC")
		id := strings.Index(claim, "id ASC")
		if created < 0 || id < 0 || created > id {
			t.Fatalf("%s order:\n%s", path, claim)
		}
	}
}

func TestExportQueueGateCountsExportRenderKindOnly(t *testing.T) {
	exportQueueGateSQL := exportQueueGateSQLText(t)
	if !strings.Contains(exportQueueGateSQL, "paused") || !strings.Contains(exportQueueGateSQL, "status <> 'cancelled'") {
		t.Fatal(exportQueueGateSQL)
	}
	if !strings.Contains(exportQueueGateSQL, "COALESCE(render_kind, 'export') = 'export'") {
		t.Fatal(exportQueueGateSQL)
	}
	if strings.Contains(exportQueueGateSQL, "<> 'export'") {
		t.Fatal("export gate counts non-export rows")
	}
}

func TestFrameLaneLaunchPreservesExportSweeper(t *testing.T) {
	start := readStitchSource(t, "encode.go")
	if strings.Count(start, "ResetStuckStitchJobs") != 1 {
		t.Fatal("frame lane added a second sweeper")
	}
	lane := sqlBetween(start, "Frame workers started", "ResetStuckStitchJobs")
	if !strings.Contains(lane, "stitchFrameWorker(") || !strings.Contains(lane, "frameWake[i]") || !strings.Contains(lane, "i < 4") {
		t.Fatalf("frame lane launch:\n%s", lane)
	}
	if strings.Contains(lane, "stitchExportMayClaim") || strings.Contains(lane, "processing.encoder_workers") {
		t.Fatal("frame launch uses the export worker gate")
	}
	if !slices.ContainsFunc(runtimecfg.Registry, func(d runtimecfg.Definition) bool {
		return d.Key == "processing.frame_workers" && d.Env == "FRAME_WORKERS" && d.Label == "Frame workers per container"
	}) {
		t.Fatal("frame worker setting missing")
	}
	body := sqlBetween(readStitchSource(t, "stitch.go"), "func processStitchBodyWithFrame", "func processCanonicalStitch")
	if strings.Count(body, "CheckExportAVStart") < 2 {
		t.Fatal("N-104 CheckExportAVStart was removed")
	}
	if !strings.Contains(body, "exportThreads > 2") || !strings.Contains(body, "exportThreads = 2") {
		t.Fatal("frame thread cap changed")
	}
}

func querySection(t *testing.T, path, start, next string) string {
	t.Helper()
	body := readStitchSource(t, path)
	i := strings.Index(body, start)
	if i < 0 {
		t.Fatalf("%s missing %s", path, start)
	}
	rest := body[i+len(start):]
	j := strings.Index(rest, next)
	if j < 0 {
		t.Fatalf("%s missing %s after %s", path, next, start)
	}
	return rest[:j]
}
