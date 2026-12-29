package encode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestStitchClaimSkipsCancelled(t *testing.T) {
	for _, status := range []string{"cancelled", "processing", "ready", "error"} {
		if stitchClaimAllowed(status) {
			t.Fatalf("claimed %s", status)
		}
	}
	if !stitchClaimAllowed("queued") {
		t.Fatal("queued job was not claimable")
	}
	if stitchRecoveryRevives("cancelled") || !stitchRecoveryRevives("processing") {
		t.Fatal("recovery would revive a cancelled job")
	}
	if stitchCancelPoll <= 0 || stitchCancelPoll > 10*time.Second {
		t.Fatalf("cancel poll %s exceeds 10s", stitchCancelPoll)
	}

	sqlText := readStitchSource(t, filepath.Join("..", "db", "sql", "queries", "stitch_queries.sql"))
	genText := readStitchSource(t, filepath.Join("..", "db", "stitch_queries.sql_gen.go"))
	claim := sqlBetween(sqlText, "-- name: FindAndLockPendingStitchJob", "-- name: UpdateStitchJobPID")
	if !strings.Contains(claim, "status = 'queued'") || !strings.Contains(claim, "status <> 'cancelled'") {
		t.Fatalf("claim predicate does not skip cancelled:\n%s", claim)
	}
	if !strings.Contains(genText, "status = 'queued'") || !strings.Contains(genText, "status <> 'cancelled'") {
		t.Fatal("generated claim does not skip cancelled")
	}
	for _, name := range []string{"RequeueAllProcessingStitchJobs", "ResetStuckStitchJobs"} {
		stmt := sqlBetween(sqlText, "-- name: "+name, "-- name:")
		if !strings.Contains(stmt, "status = 'processing'") || !strings.Contains(stmt, "status <> 'cancelled'") {
			t.Fatalf("%s can revive cancelled:\n%s", name, stmt)
		}
	}
	for _, name := range []string{"FinishStitchJobReady", "FinishStitchJobError"} {
		stmt := sqlBetween(sqlText, "-- name: "+name, "-- name:")
		if !strings.Contains(stmt, "AND status = 'processing'") {
			t.Fatalf("%s can overwrite cancelled:\n%s", name, stmt)
		}
	}
}

func TestRemoveStitchPartialSkipsArchive(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "download", "vid", "source.mp4")
	partial := filepath.Join(root, "exports", "stitch", "job.mp4")
	if err := os.MkdirAll(filepath.Dir(archive), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(partial), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partial, []byte("drop"), 0o644); err != nil {
		t.Fatal(err)
	}
	downloads := filepath.Join(root, "download")
	removeStitchPartial(archive, downloads)
	if _, err := os.Stat(archive); err != nil {
		t.Fatal(err)
	}
	removeStitchPartial(partial, downloads)
	if _, err := os.Stat(partial); !os.IsNotExist(err) {
		t.Fatalf("partial still present: %v", err)
	}
	removeStitchPartial(downloads, downloads)
	if _, err := os.Stat(downloads); err != nil {
		t.Fatal(err)
	}
}

func TestStitchKillerStopsEncode(t *testing.T) {
	killed := false
	k := &stitchKiller{}
	k.set(func() { killed = true })
	k.stop()
	if !killed {
		t.Fatal("expected the running ffmpeg to be killed")
	}
	if stitchJobCancelled(t.Context(), nil, pgtype.UUID{}) {
		t.Fatal("nil queries reported cancelled")
	}
}

func readStitchSource(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func sqlBetween(body, start, end string) string {
	i := strings.Index(body, start)
	if i < 0 {
		return ""
	}
	rest := body[i+len(start):]
	j := strings.Index(rest, end)
	if j < 0 {
		return rest
	}
	return rest[:j]
}
