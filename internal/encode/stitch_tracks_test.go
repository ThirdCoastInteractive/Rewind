package encode

import (
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestRebaseCanonicalDocumentClipsTrackAutomation(t *testing.T) {
	doc := stitch.Document{Tracks: []stitch.Track{{
		ID: "music", Kind: stitch.TrackAudio, Name: "Music",
		Clips: []stitch.TrackClip{
			{ID: "bed", VideoID: "song", StartUS: 0, DurationUS: 5_000_000, SourceInUS: 1_000_000, Volume: []stitch.AutomationPoint{{TimeUS: 0, Value: -12}, {TimeUS: 5_000_000, Value: 0, Curve: 0.5}}},
			{ID: "later", VideoID: "song", StartUS: 8_000_000, DurationUS: 1_000_000},
		},
	}}}
	next := rebaseCanonicalDocument(doc, 1_000_000, 3_000_000)
	if len(next.Tracks) != 1 || len(next.Tracks[0].Clips) != 1 {
		t.Fatalf("expected the overlapping clip on a kept lane: %+v", next.Tracks)
	}
	clip := next.Tracks[0].Clips[0]
	if clip.StartUS != 0 || clip.DurationUS != 2_000_000 || clip.SourceInUS != 2_000_000 {
		t.Fatalf("clipped range: %+v", clip)
	}
	if len(clip.Volume) == 0 || clip.Volume[0].TimeUS != 0 {
		t.Fatalf("automation was not shifted: %+v", clip.Volume)
	}
}

func TestScaleMixLanesUsesOutputPixels(t *testing.T) {
	lanes := []ffmpeg.MixLane{{X: 100, Y: 50, Width: 400, Height: 200}}
	scaleMixLanes(lanes, 1920, 1080, 960, 540)
	if lanes[0].X != 50 || lanes[0].Y != 25 || lanes[0].Width != 200 || lanes[0].Height != 100 {
		t.Fatalf("scaled lane: %+v", lanes[0])
	}
}
