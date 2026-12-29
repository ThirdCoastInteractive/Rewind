package download

import (
	"context"
	"math"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

func TestLiveSliceNextSpan(t *testing.T) {
	cases := []struct {
		name     string
		duration float64
		queued   float64
		start    float64
		end      float64
		ok       bool
	}{
		{name: "empty", duration: 0, queued: 0},
		{name: "unknown", duration: -1, queued: 0},
		{name: "not yet a window", duration: 29.9, queued: 0},
		{name: "first window uses the whole prefix", duration: 30, queued: 0, start: 0, end: 30, ok: true},
		{name: "one span per decision", duration: 90, queued: 0, start: 0, end: 30, ok: true},
		{name: "second window", duration: 60, queued: 30, start: 30, end: 60, ok: true},
		{name: "second window not ready", duration: 59.9, queued: 30},
		{name: "third window", duration: 90, queued: 60, start: 60, end: 90, ok: true},
		{name: "catch up", duration: 41831, queued: 33600, start: 33600, end: 33720, ok: true},
		{name: "exact catchup span", duration: 150, queued: 30, start: 30, end: 150, ok: true},
		{name: "negative cursor", duration: 1000, queued: -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end, ok := nextLiveSlice(tc.duration, tc.queued)
			if ok != tc.ok || start != tc.start || end != tc.end {
				t.Fatalf("nextLiveSlice(%v, %v) = %v, %v, %v want %v, %v, %v", tc.duration, tc.queued, start, end, ok, tc.start, tc.end, tc.ok)
			}
			if ok && end-start != liveSliceSeconds && end-start != liveCatchupSeconds {
				t.Fatalf("span length %v", end-start)
			}
			if ok && end > tc.duration {
				t.Fatalf("span ran past playable_through: duration %v end %v", tc.duration, end)
			}
		})
	}
}

func TestNoPublishWhenDurationUnknown(t *testing.T) {
	for _, d := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if _, ok := publishPlayableDuration(d); ok {
			t.Fatalf("published unknown duration %v", d)
		}
		if _, _, ok := nextLiveSlice(d, 0); ok {
			t.Fatalf("enqueued a window from unknown duration %v", d)
		}
	}
	through, ok := publishPlayableDuration(30.5)
	if !ok || through != 30.5 {
		t.Fatalf("through=%v ok=%v", through, ok)
	}
	if _, ok := finalDurationSeconds(0); ok {
		t.Fatal("close wrote duration_seconds without a probe")
	}
}

func TestUnknownDurationDoesNotAdvanceCursor(t *testing.T) {
	dir := t.TempDir()
	if err := writeLiveSliceCursor(dir, 30); err != nil {
		t.Fatal(err)
	}
	job := &db.DownloadJob{}
	if err := job.VideoID.Scan("11111111-1111-1111-1111-111111111111"); err != nil {
		t.Fatal(err)
	}
	if err := tickLiveSlices(context.Background(), nil, job, dir, 0); err != nil {
		t.Fatal(err)
	}
	if got := readLiveSliceCursor(dir); got != 30 {
		t.Fatalf("cursor=%v", got)
	}
}

func TestLiveDefaultsToFromStart(t *testing.T) {
	got := applyLiveFromStart(true, ytdlp.LiveOpts{})
	if !got.FromStart || got.ForceEdge {
		t.Fatalf("live opts=%+v", got)
	}
	edge := applyLiveFromStart(true, ytdlp.LiveOpts{FromStart: true, ForceEdge: true})
	if edge.FromStart || !edge.ForceEdge {
		t.Fatalf("edge opts=%+v", edge)
	}
	explicit := applyLiveFromStart(true, ytdlp.LiveOpts{FromStart: true})
	if !explicit.FromStart {
		t.Fatal("explicit from-start was cleared")
	}
	vod := applyLiveFromStart(false, ytdlp.LiveOpts{})
	if vod.FromStart {
		t.Fatal("vod must not force live-from-start")
	}
}

func TestLiveSlicePriority(t *testing.T) {
	if LiveSlicePriority != 5 {
		t.Fatalf("LiveSlicePriority=%d want 5", LiveSlicePriority)
	}
	if LiveSlicePriority >= 10 {
		t.Fatal("live slices must be hotter than an explicit captions click")
	}
	job := liveSliceTranscribeJob("vid", 300, 330)
	if job.Priority != 5 || job.Kind != plugin.KindTranscribe || job.PromptVersion != "" || job.RequestKey != "live:300" {
		t.Fatalf("job=%+v", job)
	}
	if job.RangeStart == nil || job.RangeEnd == nil || *job.RangeStart != 300 || *job.RangeEnd != 330 {
		t.Fatalf("range start=%v end=%v", job.RangeStart, job.RangeEnd)
	}
	if catchup := liveSliceTranscribeJob("vid", 300, 420); catchup.RequestKey != "live:300:420" {
		t.Fatalf("catchup range must have a distinct identity: %+v", catchup)
	}
}

func TestLiveSliceProbeSource(t *testing.T) {
	part := captureFile{path: "grow.mp4.part", size: 9000, part: true}
	small := captureFile{path: "short.mp4", size: 2000, part: false}
	got, ok := liveProbePath([]captureFile{part, small})
	if !ok || got != "short.mp4" {
		t.Fatalf("probe=%q ok=%v, .part must not beat a real file", got, ok)
	}
	got, ok = liveProbePath([]captureFile{part})
	if !ok || got != "grow.mp4.part" {
		t.Fatalf("part probe=%q ok=%v", got, ok)
	}
	if _, ok = liveProbePath(nil); ok {
		t.Fatal("empty dir has no probe")
	}
}

func TestLiveSliceCursor(t *testing.T) {
	dir := t.TempDir()
	if got := readLiveSliceCursor(dir); got != 0 {
		t.Fatalf("missing cursor=%v", got)
	}
	if err := writeLiveSliceCursor(dir, 300); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(liveSliceStatePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"queued_until":300}` {
		t.Fatalf("state=%s", raw)
	}
	if got := readLiveSliceCursor(dir); got != 300 {
		t.Fatalf("cursor=%v", got)
	}
}

func TestPausedLiveSliceKeepsCursor(t *testing.T) {
	dir := t.TempDir()
	if err := writeLiveSliceCursor(dir, 60); err != nil {
		t.Fatal(err)
	}
	ctx := runtimecfg.WithSnapshot(context.Background(), runtimecfg.Snapshot{"ml.paused": true})
	job := &db.DownloadJob{}
	var id pgtype.UUID
	if err := id.Scan("11111111-1111-1111-1111-111111111111"); err != nil {
		t.Fatal(err)
	}
	job.VideoID = id
	if err := tickLiveSlices(ctx, nil, job, dir, 1000); err != nil {
		t.Fatal(err)
	}
	if got := readLiveSliceCursor(dir); got != 60 {
		t.Fatalf("paused capture advanced transcription cursor to %v", got)
	}
}
