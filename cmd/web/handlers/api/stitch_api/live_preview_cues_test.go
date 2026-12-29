package stitch_api

import (
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestPreviewSourceWindowsPadsPictureRange(t *testing.T) {
	doc := stitch.Document{
		FPS: 30,
		Segments: []stitch.Segment{
			{ID: "g", Type: "gap", VideoID: "gap-vid", StartUS: 0, DurationUS: 1_000_000},
			{ID: "t", Type: "title", VideoID: "title-vid", StartUS: 1_000_000, DurationUS: 1_000_000, SourceInUS: 1_000_000},
			{ID: "a", Type: "clip", VideoID: "v1", StartUS: 2_000_000, SourceInUS: 10_000_000, DurationUS: 3_000_000},
			{ID: "b", Type: "clip", VideoID: "v1", StartUS: 5_000_000, SourceInUS: 40_000_000, DurationUS: 1_000_000},
			{ID: "c", Type: "clip", VideoID: "", StartUS: 6_000_000, DurationUS: 1_000_000},
		},
	}
	got := previewSourceWindows(doc)
	if len(got) != 1 {
		t.Fatalf("videos %#v", got)
	}
	windows := got["v1"]
	want := [][2]float64{{8, 15}, {38, 43}}
	if len(windows) != len(want) {
		t.Fatalf("windows %#v", windows)
	}
	for i := range want {
		if windows[i] != want[i] {
			t.Fatalf("window %d got %#v want %#v", i, windows[i], want[i])
		}
	}
}

func TestPreviewCuesEmpty(t *testing.T) {
	for _, raw := range []string{"", "  ", "null", "[]"} {
		if !previewCuesEmpty([]byte(raw)) {
			t.Fatalf("%q was not empty", raw)
		}
	}
	if previewCuesEmpty([]byte(`[{"start":1,"end":2}]`)) {
		t.Fatal("cue array was empty")
	}
}
