package encode

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestProgressFromFFmpegCapsRenderAt99AndParsesSpeed(t *testing.T) {
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	progress := ProgressFromFFmpeg(ffmpeg.Progress{OutTimeUS: 12_000_000, Speed: "2.5x"}, 10_000_000, now)
	if progress.Percent != 99 || progress.OutUS != 12_000_000 || progress.Stage != ExportStageRender {
		t.Fatalf("unexpected progress: %+v", progress)
	}
	if progress.Speed == nil || *progress.Speed != 2.5 {
		t.Fatalf("speed = %v, want 2.5", progress.Speed)
	}
	if eta := ProgressETASeconds(20_000_000, 10_000_000, progress.Speed); eta == nil || *eta != 4 {
		t.Fatalf("eta = %v, want 4 seconds", eta)
	}
}

func TestSaveExportPosterUsesCompleteAtomicFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "job.poster.png")
	want := []byte("poster bytes")
	gotPath, err := SaveExportPoster(path, want)
	if err != nil || gotPath != path {
		t.Fatalf("save path=%q err=%v", gotPath, err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(want) {
		t.Fatalf("poster contents=%q err=%v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("temporary poster file leaked: %v err=%v", entries, err)
	}
}

func TestExportPosterTimeUSUsesImmutableRangeOrSnapshotTimeline(t *testing.T) {
	ranged := stitch.RenderSnapshot{Options: stitch.RenderOptions{Scope: "range", StartUS: 3_000_000, EndUS: 9_000_000}}
	got, err := ExportPosterTimeUS(ranged)
	if err != nil || got != 5_000_000 {
		t.Fatalf("range poster time = %d, %v; want 5000000", got, err)
	}
	full := stitch.RenderSnapshot{Resolved: []stitch.ResolvedRenderSegment{{StartUS: 0, DurationUS: 12_000_000}}}
	got, err = ExportPosterTimeUS(full)
	if err != nil || got != 4_000_000 {
		t.Fatalf("full poster time = %d, %v; want 4000000", got, err)
	}
}

func TestProgressWriteDueThrottlesToOneSecond(t *testing.T) {
	now := time.Now()
	if !ProgressWriteDue(time.Time{}, now) || ProgressWriteDue(now, now.Add(999*time.Millisecond)) || !ProgressWriteDue(now, now.Add(time.Second)) {
		t.Fatal("progress write throttle did not enforce one-second interval")
	}
}

func TestExportLogRingKeepsLast200Lines(t *testing.T) {
	ring := &exportLogRing{}
	var input strings.Builder
	for i := 0; i < 205; i++ {
		input.WriteString("line-")
		input.WriteString(strconv.Itoa(i))
		input.WriteByte('\n')
	}
	if _, err := ring.Write([]byte(input.String())); err != nil {
		t.Fatal(err)
	}
	lines := ring.snapshot()
	if len(lines) != exportLogTailLines || lines[0] != "line-5" || lines[len(lines)-1] != "line-204" {
		t.Fatalf("unexpected tail size/content: %d %q..%q", len(lines), lines[0], lines[len(lines)-1])
	}
}

func TestExportLogTailBoundsLongLiveLineAndReturnsLastLines(t *testing.T) {
	ring := &exportLogRing{}
	long := strings.Repeat("x", exportLogLineBytes+100)
	_, _ = ring.Write([]byte(long))
	_, _ = ring.Write([]byte("\nsecond\nthird\n"))
	got := ring.snapshot()
	if len(got) != 3 || !strings.HasPrefix(got[0], "[line truncated] ") || !strings.HasSuffix(got[0], strings.Repeat("x", 16)) || got[1] != "second" || got[2] != "third" {
		t.Fatalf("live tail=%v", got)
	}

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "stitch"), 0o755); err != nil {
		t.Fatal(err)
	}
	jobID := "2d9a8f80-3c7d-4895-95f7-36497bf09a12"
	path := filepath.Join(root, "stitch", jobID+".attempt-1.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("old\n", 20)+strings.Repeat("x", exportLogLineBytes+100)+"\nlast\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lines, err := ReadLatestExportLogTail(root, jobID, 2)
	if err != nil || len(lines) != 2 || !strings.HasPrefix(lines[0], "[line truncated] ") || lines[1] != "last" {
		t.Fatalf("file tail=%v err=%v", lines, err)
	}
}
