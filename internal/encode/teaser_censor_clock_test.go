package encode

import (
	"context"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestTeaserCensorClockAcrossCameraChange(t *testing.T) {
	layout := &stitch.TeaserLayout{
		Mode: stitch.TeaserLayoutTwoSpeakers, Split: "50/50",
		Crops: []stitch.TeaserCrop{{Width: 1, Height: .5}, {Y: .5, Width: 1, Height: .5}},
		Keyframes: []stitch.TeaserKeyframe{{
			At: 2, Split: "60/40",
			Crops: []stitch.TeaserCrop{{Width: 1, Height: .6}, {Y: .6, Width: 1, Height: .4}},
		}},
	}
	resolved := stitch.ResolvedRenderSegment{
		Type: "video", Layout: layout, SourceInUS: 10_000_000, StartUS: 5_000_000, DurationUS: 5_000_000,
	}
	var snap stitch.RenderSnapshot
	snap.Document.CensorMarks = []stitch.CensorMark{
		{StartUS: 6_900_000, EndUS: 7_100_000},
		{StartUS: 8_500_000, EndUS: 9_000_000},
	}
	for _, mode := range []string{"silence", "tone", "pitch", "clip"} {
		t.Run(mode, func(t *testing.T) {
			snap.Timeline.CensorMode = mode
			var raw stitchSegmentJSON
			applyCanonicalSound(&raw, resolved, snap)
			base := ffmpeg.Segment{Start: 10 * time.Second, Duration: 5 * time.Second, HasAudio: true, AudioFilters: raw.AudioFilters}
			applySegmentAudio(&base, raw)
			pieces, _, err := appendExpanded(context.Background(), nil, nil, 1080, 1920, base, encoderLayout(layout), nil, "test", false, "", "")
			if err != nil || len(pieces) != 2 {
				t.Fatalf("expected two camera views, got %d, err %v", len(pieces), err)
			}
			a, b := pieces[0], pieces[1]
			if !a.AudioSplit || a.AudioStart != 10*time.Second || a.AudioDuration != 5*time.Second || a.AudioAt != 5*time.Second {
				t.Fatalf("wrong audio range %+v", a)
			}
			if b.HasAudio || len(b.AudioFilters) != 0 || len(b.ManualSpans) != 0 {
				t.Fatal("second view replayed the first view's audio or marks")
			}
			if mode == "clip" {
				if len(a.ManualSpans) != 2 || a.ManualSpans[1].Start != 3.5 {
					t.Fatalf("clip marks %+v", a.ManualSpans)
				}
			} else if len(a.AudioFilters) == 0 {
				t.Fatal("missing manual censor filter")
			}
		})
	}
}
