package video_api

import (
	"testing"

	"thirdcoast.systems/rewind/internal/contextwindow"
)

func TestClipReadyTranscriptMatchesCoverageRule(t *testing.T) {
	cues := []byte(`[{"start":0,"end":100,"text":"hello"}]`)
	full := []contextwindow.Span{{Start: 0, End: 95}}
	if !clipReadyTranscript("hello", cues, nil, full) {
		t.Fatal("95 percent coverage should be ready")
	}
	if clipReadyTranscript("hello", cues, nil, []contextwindow.Span{{Start: 0, End: 94}}) {
		t.Fatal("94 percent coverage should not be ready")
	}
	if clipReadyTranscript("hello", cues, nil, nil) {
		t.Fatal("missing context windows should not be ready")
	}
	if clipReadyTranscript("", nil, nil, full) {
		t.Fatal("missing transcript should not be ready")
	}
	if clipReadyTranscript("[no audio]", nil, nil, full) {
		t.Fatal("silence placeholder should not be ready")
	}
}

func TestReadySummaryMatchesCueCoverage(t *testing.T) {
	cues := []byte(`[{"start":0,"end":100,"text":"hello"},{"start":5,"end":9,"text":"world"}]`)
	windows := []contextwindow.Span{{Start: 0, End: 95}}
	for _, coverage := range []string{"null", "[[0,102]]", `[{"start":0,"end":105}]`} {
		for _, skipped := range [][]contextwindow.Span{nil, {{Start: 95, End: 105}}} {
			want := clipReadyTranscript("hello", cues, []byte(coverage), windows, skipped...)
			if got := contextwindow.MeasureFromCueEnd(100, []byte(coverage), windows, skipped).Ready; got != want {
				t.Fatalf("coverage %s skipped %v: got %v, want %v", coverage, skipped, got, want)
			}
		}
	}
}

func TestWithReadyClipAssetsKeepsExistingFilters(t *testing.T) {
	got := withReadyClipAssets([]string{"thumbnail", "transcript"})
	want := map[string]int{}
	for _, name := range got {
		want[name]++
	}
	if want["thumbnail"] != 1 || want["transcript"] != 1 || want["context"] != 1 || len(got) != 3 {
		t.Fatalf("assets = %#v", got)
	}
}
