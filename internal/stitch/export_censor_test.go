package stitch

import (
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestForceCensorOffDoesNotFallbackBleep(t *testing.T) {
	on := censor.Options{Enabled: true, Mode: "silence", Extra: "dance"}
	off := forceCensorOff(RenderOptions{Censor: &on})
	if off.Censor == nil || off.Censor.Enabled || off.Censor.Extra != "dance" {
		t.Fatalf("show censor flag did not stay off: %+v", off.Censor)
	}
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "cut", Type: "clip", VideoID: "video", DurationUS: 40_000_000}}}
	cues := map[string][]censor.RichCue{"video": {{Start: 30.57, End: 35.57, Text: "You wanna dance"}}}
	timeline, err := ProjectTimeline(d, off.Censor, cues)
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline.CensorIntervals) != 0 || len(timeline.FallbackWords) != 0 {
		t.Fatalf("disabled show censor beeped %+v fallback %#v", timeline.CensorIntervals, timeline.FallbackWords)
	}
}

func TestCensorSourceIDsIncludeMixedTracksAndRequireKnownSources(t *testing.T) {
	const redbar = "00000000-0000-4000-8000-000000000001"
	const kino = "00000000-0000-4000-8000-000000000002"
	doc := Document{Segments: []Segment{{Type: "title"}, {Type: "clip", VideoID: redbar}, {Type: "clip", VideoID: redbar}}, Tracks: []Track{{Kind: TrackAudio, Clips: []TrackClip{{VideoID: kino}}}}}
	if ids, ok := censorSourceIDs(doc); !ok || len(ids) != 2 {
		t.Fatalf("mixed sources: %v, %v", ids, ok)
	}
	doc.Tracks[0].Mute = true
	if ids, ok := censorSourceIDs(doc); !ok || len(ids) != 1 || ids[0].String() != redbar {
		t.Fatalf("muted track: %v, %v", ids, ok)
	}
	doc.Segments = append(doc.Segments, Segment{Type: "stitch"})
	if _, ok := censorSourceIDs(doc); ok {
		t.Fatal("an unidentified source cannot grant an uncensored upload")
	}
	if _, ok := censorSourceIDs(Document{}); ok {
		t.Fatal("a missing render snapshot cannot grant an uncensored upload")
	}
}
