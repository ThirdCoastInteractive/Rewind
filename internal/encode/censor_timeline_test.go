package encode

import (
	"math"
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/censor"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestCensorReportUsesExportTimelineOffsets(t *testing.T) {
	job := &censorJob{opt: censor.Options{Enabled: true}}
	job.absorb(censorPass{Events: []censorEvent{{
		VideoID: "first", Word: "fuck", Source: 24596.7,
		Span: &censor.Span{Word: "fuck", Start: 3.57, End: 4.05},
	}}}, true, 11*time.Second)
	job.absorb(censorPass{Events: []censorEvent{{
		VideoID: "second", Word: "shit", Source: 24639.2, Failed: true,
		Fail: &FailedWord{Word: "shit", ExportTime: 5.08, SourceTime: 24639.2},
	}}}, false, 52*time.Second+70*time.Millisecond)

	got := job.censorResult()
	if got.SpanTimebase != "export" || len(got.Spans) != 1 || len(got.FailedWords) != 1 {
		t.Fatalf("censor report metadata: %#v", got)
	}
	if !closeSeconds(got.Spans[0].Start, 14.57) || !closeSeconds(got.Spans[0].End, 15.05) {
		t.Fatalf("span should be reported on export timeline, got %#v", got.Spans[0])
	}
	if !closeSeconds(got.FailedWords[0].ExportTime, 57.15) {
		t.Fatalf("failed word should include segment output offset, got %#v", got.FailedWords[0])
	}
}

func TestSegmentOutputStartUsesCanonicalTimelineAndTransition(t *testing.T) {
	transition := &ffmpeg.Transition{Duration: time.Second}
	if got := segmentOutputStart(12*time.Second, transition, 0); got != 11*time.Second {
		t.Fatalf("legacy transition start = %s, want 11s", got)
	}
	if got := segmentOutputStart(12*time.Second, transition, 52_300_000); got != 52*time.Second+300*time.Millisecond {
		t.Fatalf("canonical timeline start = %s", got)
	}
}

func closeSeconds(got, want float64) bool { return math.Abs(got-want) < 1e-9 }
