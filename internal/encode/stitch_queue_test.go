package encode

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStitchSlotCountFollowsExportLimit(t *testing.T) {
	exportAdmitTurn.mu.Lock()
	exportAdmitTurn.next = time.Time{}
	exportAdmitTurn.mu.Unlock()
	if stitchSlotCount(5, 6) != 6 {
		t.Fatal("export page limit lost to the encoder worker setting")
	}
	if stitchSlotCount(5, 0) != 5 {
		t.Fatal("automatic queue concurrency dropped the encoder cap")
	}
	if stitchSlotCount(5, 2) != 5 {
		t.Fatal("a lower page limit shrank the parked slot count")
	}
	if stitchSlotCount(0, 6) != 6 {
		t.Fatal("a missing encoder count ignored the page limit")
	}
	now := time.Date(2026, 11, 12, 17, 0, 0, 0, time.UTC)
	if !takeExportAdmitTurn(now) || takeExportAdmitTurn(now.Add(time.Second)) {
		t.Fatal("memory floor let two claims share one reading")
	}
	if !takeExportAdmitTurn(now.Add(3 * time.Second)) {
		t.Fatal("memory floor did not open for the next claim")
	}
	worker := sqlBetween(readStitchSource(t, "stitch.go"), "func stitchWorker", "func processStitch")
	slot := strings.Index(worker, "awaitStitchSlot")
	claim := strings.Index(worker, "FindAndLockPendingStitchJob")
	if slot < 0 || claim < 0 || slot > claim {
		t.Fatal("stitch slot gate must run before claim")
	}
	if strings.Contains(worker, `WaitWorker(ctx, "processing.encoder_workers"`) {
		t.Fatal("stitch workers are still capped only by encoder workers")
	}
}

func TestPauseSkipsClaim(t *testing.T) {
	if stitchExportClaimAllowed(exportClaimGate{Paused: true, FreeKnown: true, FreeBytes: 1 << 30}) {
		t.Fatal("paused worker claimed")
	}
	if !stitchExportClaimAllowed(exportClaimGate{}) {
		t.Fatal("default gate refused a claim")
	}
	if stitchExportClaimAllowed(exportClaimGate{Concurrency: 2, Processing: 2}) {
		t.Fatal("claimed at the concurrency cap")
	}
	if stitchExportClaimAllowed(exportClaimGate{Concurrency: 1, Index: 1}) {
		t.Fatal("surplus worker claimed")
	}
	if !stitchExportClaimAllowed(exportClaimGate{Concurrency: 2, Processing: 1, Index: 0}) {
		t.Fatal("under the cap")
	}
	if stitchExportClaimAllowed(exportClaimGate{MemoryLimitBytes: 100, FreeKnown: true, FreeBytes: 99}) {
		t.Fatal("claimed below the memory floor")
	}
	if stitchExportClaimAllowed(exportClaimGate{MemoryLimitBytes: 100, FreeKnown: false, FreeBytes: 1 << 40}) {
		t.Fatal("claimed without a memory reading")
	}
	if !stitchExportClaimAllowed(exportClaimGate{MemoryLimitBytes: 100, FreeKnown: true, FreeBytes: 100}) {
		t.Fatal("free memory at the floor should claim")
	}
	exportQueueGateSQL := exportQueueGateSQLText(t)
	if !strings.Contains(exportQueueGateSQL, "paused") || !strings.Contains(exportQueueGateSQL, "status <> 'cancelled'") {
		t.Fatal(exportQueueGateSQL)
	}
	worker := sqlBetween(readStitchSource(t, "stitch.go"), "func stitchWorker", "func processStitch")
	pause := strings.Index(worker, "stitchExportMayClaim")
	claim := strings.Index(worker, "FindAndLockPendingStitchJob")
	if pause < 0 || claim < 0 || pause > claim {
		t.Fatal("pause check must run before claim")
	}
}

func TestShortJobSortsBeforeLong(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	long := stitchClaimJob{ID: "long", Priority: 100, Created: now.Add(-time.Hour), Width: 1920, Height: 1080, Duration: 10 * time.Minute}
	short := stitchClaimJob{ID: "short", Priority: 100, Created: now, Width: 1080, Height: 1920, Duration: 10 * time.Minute}
	got := orderStitchClaims([]stitchClaimJob{long, short})
	if len(got) != 2 || got[0].ID != "short" || got[1].ID != "long" {
		t.Fatalf("%v", idsOf(got))
	}
	brief := stitchClaimJob{ID: "brief", Priority: 100, Created: now, Width: 1920, Height: 1080, Duration: 30 * time.Second}
	if orderStitchClaims([]stitchClaimJob{long, brief})[0].ID != "brief" {
		t.Fatal("duration under 60s did not jump the long job")
	}
	aspect := stitchClaimJob{ID: "aspect", Priority: 100, Created: now, Aspect: "9:16", Duration: 10 * time.Minute}
	if orderStitchClaims([]stitchClaimJob{long, aspect})[0].ID != "aspect" {
		t.Fatal("9:16 did not jump the long job")
	}
	exact := stitchClaimJob{ID: "minute", Priority: 100, Created: now.Add(-2 * time.Hour), Width: 1920, Height: 1080, Duration: 60 * time.Second}
	earlier := stitchClaimJob{ID: "earlier", Priority: 100, Created: now.Add(-3 * time.Hour), Width: 1920, Height: 1080, Duration: 2 * time.Minute}
	if orderStitchClaims([]stitchClaimJob{exact, earlier})[0].ID != "earlier" {
		t.Fatal("60s counted as a short")
	}
	urgent := stitchClaimJob{ID: "urgent", Priority: 1, Created: now, Width: 1920, Height: 1080, Duration: 30 * time.Minute}
	if orderStitchClaims([]stitchClaimJob{short, urgent})[0].ID != "urgent" {
		t.Fatal("lower priority did not run first")
	}
	other := stitchClaimJob{ID: "other-long", Priority: 100, Created: now.Add(-30 * time.Minute), Width: 1920, Height: 1080, Duration: 5 * time.Minute}
	if orderStitchClaims([]stitchClaimJob{other, long})[0].ID != "long" {
		t.Fatal("equal priority did not keep created_at order")
	}
	frame := stitchClaimJob{ID: "frame", Kind: "frame", Priority: 100, Created: now.Add(-2 * time.Hour), Duration: time.Microsecond}
	preview := stitchClaimJob{ID: "preview", Kind: "preview", Priority: 100, Created: now.Add(-time.Hour), Duration: 15 * time.Second}
	if got := orderStitchClaims([]stitchClaimJob{frame, long})[0]; got.ID != "long" {
		t.Fatalf("same-priority long export lost to a short frame: %s", got.ID)
	}
	if got := orderStitchClaims([]stitchClaimJob{preview, brief})[0]; got.ID != "brief" {
		t.Fatalf("same-priority export lost to a short preview: %s", got.ID)
	}
	urgentFrame := stitchClaimJob{ID: "urgent-frame", Kind: "frame", Priority: 1, Created: now}
	if got := orderStitchClaims([]stitchClaimJob{long, urgentFrame})[0]; got.ID != "urgent-frame" {
		t.Fatalf("explicit priority did not outrank render kind: %s", got.ID)
	}

	for _, path := range []string{
		filepath.Join("..", "db", "sql", "queries", "stitch_queries.sql"),
		filepath.Join("..", "db", "stitch_queries.sql_gen.go"),
	} {
		claim := sqlBetween(readStitchSource(t, path), "FindAndLockPendingStitchJob", "UpdateStitchJobPID")
		if !strings.Contains(claim, "status = 'queued'") || !strings.Contains(claim, "status <> 'cancelled'") {
			t.Fatalf("%s dropped the cancelled guard", path)
		}
		pri := strings.Index(claim, "priority ASC")
		queuePos := strings.Index(claim, "queue_pos ASC NULLS LAST")
		kind := strings.Index(claim, "COALESCE(j.render_kind, 'export') = 'export'")
		short := strings.Index(claim, "j.is_short")
		created := strings.Index(claim, "j.created_at ASC")
		id := strings.Index(claim, "j.id ASC")
		if pri < 0 || queuePos < 0 || kind < 0 || short < 0 || created < 0 || id < 0 || pri > queuePos || queuePos > kind || kind > short || short > created || created > id {
			t.Fatalf("%s claim order:\n%s", path, claim)
		}
	}
	mig := readStitchSource(t, filepath.Join("..", "db", "sql", "migrations", "00132_export_queue_control.sql"))
	if !strings.Contains(mig, "CREATE OR REPLACE FUNCTION stitch_export_is_short") || !strings.Contains(mig, "ADD COLUMN IF NOT EXISTS priority") {
		t.Fatal("migration missing priority or short claim")
	}
}

func idsOf(jobs []stitchClaimJob) []string {
	out := make([]string, len(jobs))
	for i, job := range jobs {
		out[i] = job.ID
	}
	return out
}
