package stitch

import "testing"

func TestOverlayClocksUseOriginalSecondsAcrossCutsSpeechAndRange(t *testing.T) {
	overlays := []Overlay{{Kind: SourceTimestamp, ID: "src", Visible: true, EndUS: 4e6}, {Kind: DeadAirTally, ID: "total", Visible: true, EndUS: 4e6}}
	tl := Timeline{Overlays: overlays, Segments: []TimelineSegment{
		{Type: "video", VideoID: "a", StartUS: 0, EndUS: 2e6, SourceInUS: 10e6, SourceRate: 2},
		{Type: "video", VideoID: "a", StartUS: 2e6, EndUS: 4e6, SourceInUS: 60e6, SourceRate: 2},
	}}
	clocks := overlayClocks(tl, map[string][]speechRange{"a": {{11e6, 13e6}, {60e6, 61e6}}})
	for _, v := range []struct {
		at            int64
		source, tally string
	}{
		{0, "Source 00:00:10", "Dead air 00:00:00"},
		{1e6, "Source 00:00:12", "Dead air 00:00:01"},
		{2e6, "Source 00:01:00", "Dead air 00:00:02"},
		{35e5, "Source 00:01:03", "Dead air 00:00:04"},
	} {
		result := ClockTextOverlays(overlays, clocks, v.at, v.at+1)
		if len(result) != 2 || result[0].Text != v.source || result[1].Text != v.tally {
			t.Fatalf("at %d: %+v", v.at, result)
		}
	}
	if cues := ClockTextOverlays(overlays, overlayClocks(tl, nil), 0, 1); len(cues) != 1 || cues[0].ID != "src" {
		t.Fatalf("unanalysed source counted as dead air: %v", cues)
	}
}
