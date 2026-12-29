package ingest

import (
	"context"
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestAssetRegenStepsStreamsFirst(t *testing.T) {
	got := assetRegenSteps("all")
	want := []string{"streams", "thumbnail", "preview", "waveform", "captions", "seek"}
	if len(got) != len(want) {
		t.Fatalf("order %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order %v", got)
		}
	}
	if assetRegenSteps("preview")[0] != "preview" {
		t.Fatal("single scope")
	}
}

func TestFFmpegProgressPercent(t *testing.T) {
	ctx := withIngestProgress(context.Background())
	setIngestStep(ctx, "preview", previewStepSeconds)
	noteFFmpegProgress(ctx, ffmpeg.Progress{OutTimeUS: 3_000_000, Progress: "continue"})
	step, pct, ok := ParseIngestProgress(ingestProgressJSON(ctx))
	if !ok || step != "preview" {
		t.Fatalf("step %q ok %v", step, ok)
	}
	if pct < 49 || pct > 51 {
		t.Fatalf("percent %v", pct)
	}
	noteFFmpegProgress(ctx, ffmpeg.Progress{OutTimeUS: 6_000_000, Progress: "end"})
	_, pct, _ = ParseIngestProgress(ingestProgressJSON(ctx))
	if pct != 100 {
		t.Fatalf("end percent %v", pct)
	}
}

func TestHeartbeatInterval(t *testing.T) {
	if ingestHeartbeatEvery <= 0 || ingestHeartbeatEvery > time.Minute {
		t.Fatal(ingestHeartbeatEvery)
	}
}

func TestParseIngestProgressEmpty(t *testing.T) {
	if _, _, ok := ParseIngestProgress(nil); ok {
		t.Fatal("nil")
	}
	if _, _, ok := ParseIngestProgress([]byte(`{}`)); ok {
		t.Fatal("empty object")
	}
	if _, _, ok := ParseIngestProgress([]byte(`{"percent":12}`)); ok {
		t.Fatal("percent without a step")
	}
}
