package encode

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func TestCanonicalWindowPreservesSourceAcrossPreviews(t *testing.T) {
	original := stitch.RenderSnapshot{
		Document: stitch.Document{
			Segments: []stitch.Segment{
				{ID: "first", Type: "video", DurationUS: 1_000_000},
				{ID: "second", Type: "video", StartUS: 1_000_000, DurationUS: 5_000_000},
			},
			Effects: []ffmpeg.TimedEffect{{ID: "effect", Kind: "reverse", StartUS: 2_000_000, EndUS: 3_000_000}},
			Captions: []stitch.Caption{
				{ID: "before", Text: "Previous", EndUS: 1_000_000},
				{ID: "edited", Text: "Human correction", StartUS: 1_500_000, EndUS: 4_000_000,
					Words: []stitch.Word{{Text: "Human", StartUS: 1_500_000, EndUS: 2_000_000}, {Text: "correction", StartUS: 2_300_000, EndUS: 3_500_000}}},
			},
			Tracks: []stitch.Track{{ID: "mix", Clips: []stitch.TrackClip{{ID: "bed", DurationUS: 5_000_000,
				EQ: &stitch.ClipEQ{Bands: []stitch.EQBand{{Gain: []stitch.AutomationPoint{{TimeUS: 0, Value: -3}, {TimeUS: 5_000_000, Value: 3}}}}}}}}},
		},
		Resolved: []stitch.ResolvedRenderSegment{{ID: "second", Type: "video", StartUS: 1_000_000, DurationUS: 5_000_000}},
	}
	before, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		window := original
		if _, _, err := sliceCanonicalWindow(&window, 2_500_000, 3_250_000); err != nil {
			t.Fatal(err)
		}
		if len(window.Document.Captions) != 1 {
			t.Fatalf("preview %d lost edited caption", i)
		}
		c := window.Document.Captions[0]
		if c.Text != "Human correction" || len(c.Words) != 1 || c.Words[0].Text != "correction" || c.Words[0].StartUS != 0 || c.Words[0].EndUS != 750_000 {
			t.Fatalf("preview %d: %#v", i, c)
		}
		if window.Document.Tracks[0].Clips[0].EQ.Bands[0].Gain[0].Value == -3 {
			t.Fatal("preview did not trim EQ automation")
		}
		after, err := json.Marshal(original)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("preview %d mutated the caller's project", i)
		}
	}
}

func TestCanonicalWindowAlignedPause(t *testing.T) {
	for _, tc := range []struct {
		name, alignment                         string
		override, missing, malformed, wantError bool
	}{
		{name: "cue", alignment: "valid"},
		{name: "override", alignment: "valid", override: true},
		{name: "pending", alignment: "pending", override: true, wantError: true},
		{name: "missing", alignment: "valid", missing: true, wantError: true},
		{name: "malformed", alignment: "valid", malformed: true, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := stitch.Caption{ID: "cue", EndUS: 3_000_000, Text: "Human correction", Alignment: tc.alignment,
				Style: stitch.CaptionStyle{WordHighlight: !tc.override}}
			if tc.malformed {
				c.Words = []stitch.Word{{Text: "Human", StartUS: 100_000, EndUS: 100_000}}
			} else if !tc.missing {
				c.Words = []stitch.Word{{Text: "Human", EndUS: 1_000_000}, {Text: "correction", StartUS: 2_000_000, EndUS: 3_000_000}}
			}
			snap := stitch.RenderSnapshot{
				Document: stitch.Document{Width: 320, Height: 180, Captions: []stitch.Caption{c}},
				Resolved: []stitch.ResolvedRenderSegment{{ID: "video", Type: "video", DurationUS: 3_000_000}},
				Options:  stitch.RenderOptions{WordHighlight: tc.override},
			}
			if _, _, err := sliceCanonicalWindow(&snap, 1_000_000, 2_000_000); err != nil {
				t.Fatal(err)
			}
			doc, highlight := applyCanonicalWordHighlight(snap.Document, snap.Options)
			ass, err := CompileCanonicalCaptions(doc, "ass", highlight)
			if tc.wantError {
				if err == nil || !strings.Contains(err.Error(), "pending word alignment") {
					t.Fatalf("expected pending alignment error, got %v", err)
				}
				return
			}
			if err != nil || !strings.Contains(ass, c.Text) || len(doc.Captions[0].Words) != 0 {
				t.Fatalf("pause must display edited text without inventing a word: %q %v", ass, err)
			}
		})
	}
}

func BenchmarkRebaseCanonicalTimeline(b *testing.B) {
	timeline := stitch.Timeline{DurationUS: 3_600_000_000}
	for i := int64(0); i < 3600; i++ {
		start := i * 1_000_000
		timeline.Captions = append(timeline.Captions, stitch.TimelineCaption{Caption: stitch.Caption{Text: "One second", StartUS: start, EndUS: start + 1_000_000, Words: []stitch.Word{{Text: "One", StartUS: start, EndUS: start + 500_000}, {Text: "second", StartUS: start + 500_000, EndUS: start + 1_000_000}}}})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got := rebaseCanonicalTimeline(timeline, 1_800_000_000, 1_803_000_000)
		if len(got.Captions) != 3 {
			b.Fatalf("got %d captions", len(got.Captions))
		}
	}
}
