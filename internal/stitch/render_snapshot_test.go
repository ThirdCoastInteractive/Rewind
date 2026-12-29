package stitch

import (
	"bytes"
	"encoding/json"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestCompileRenderSnapshotAddsGapsAndPreservesFrozenMetadata(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "a", Type: "clip", StartUS: 0, DurationUS: 1_000_000, SourceInUS: 7_000_000, Legacy: []byte(`{"crops":[1]}`)}, {ID: "b", Type: "clip", StartUS: 2_000_000, DurationUS: 500_000, SourceInUS: 9_000_000}}}
	s, err := BuildRenderSnapshot(d, RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := CompileRenderSnapshot(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 3 || out[1]["type"] != "gap" {
		t.Fatalf("unexpected compiled output: %#v", out)
	}
	if string(out[0]["legacy"].(json.RawMessage)) != "{\"crops\":[1]}" {
		t.Fatal("metadata changed")
	}
}

func TestCompileRenderSnapshotPreservesExplicitUnityGain(t *testing.T) {
	out, err := CompileRenderSnapshot(RenderSnapshot{Resolved: []ResolvedRenderSegment{{
		ID: "clip", Type: "clip", DurationUS: 1_000_000, GainDB: 0, GainDBSet: true,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := out[0]["gain_db"]; !ok || value != float64(0) {
		t.Fatalf("compiled snapshot lost explicit unity gain: %#v", out[0])
	}
}

func TestRenderOptionsWordHighlightTriStateRoundTrips(t *testing.T) {
	for _, tc := range []struct {
		name          string
		value         RenderOptions
		wantSet, want bool
	}{
		{name: "inherit", value: RenderOptions{}, wantSet: false, want: false},
		{name: "explicit on", value: RenderOptions{WordHighlight: true, WordHighlightSet: true}, wantSet: true, want: true},
		{name: "explicit off", value: RenderOptions{WordHighlightSet: true}, wantSet: true, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(tc.value)
			if err != nil {
				t.Fatal(err)
			}
			var got RenderOptions
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if got.WordHighlightSet != tc.wantSet || got.WordHighlight != tc.want {
				t.Fatalf("round trip %s -> %+v", data, got)
			}
		})
	}
	var legacy RenderOptions
	if err := json.Unmarshal([]byte(`{"word_highlight":false}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.WordHighlightSet {
		t.Fatalf("legacy false should preserve per-caption styles: %+v", legacy)
	}
	legacyJSON, err := json.Marshal(RenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(legacyJSON, []byte(`"word_highlight":false`)) || bytes.Contains(legacyJSON, []byte(`word_highlight_set`)) {
		t.Fatalf("unset highlight serialization changed the historical request shape: %s", legacyJSON)
	}
	var legacyOn RenderOptions
	if err := json.Unmarshal([]byte(`{"word_highlight":true}`), &legacyOn); err != nil {
		t.Fatal(err)
	}
	if !legacyOn.HasWordHighlightOverride() {
		t.Fatalf("legacy true should remain an explicit override: %+v", legacyOn)
	}
}

func TestResolveCaptionModeUsesSameProjectAndRequestPrecedence(t *testing.T) {
	for _, tc := range []struct{ request, project, want string }{
		{"", "", "burn"},
		{"", "none", "none"},
		{"", "burn", "burn"},
		{"", "srt", "srt"},
		{"", "vtt", "vtt"},
		{"none", "burn", "none"},
		{"burn", "srt", "burn"},
	} {
		if got := ResolveCaptionMode(tc.request, tc.project); got != tc.want {
			t.Errorf("ResolveCaptionMode(%q, %q) = %q, want %q", tc.request, tc.project, got, tc.want)
		}
	}
}

func TestRenderSnapshotFreezesSegmentLayout(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1080, Height: 1920, Segments: []Segment{{ID: "a", Type: "clip", StartUS: 0, DurationUS: 1_000_000, Layout: &TeaserLayout{Mode: TeaserLayoutSingleSpeaker, Crops: []TeaserCrop{{X: .1, Y: .2, Width: .4, Height: .6}}}}}}
	s, err := BuildRenderSnapshot(d, RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	d.Segments[0].Layout.Crops[0].X = .9
	if s.Resolved[0].Layout == nil || s.Resolved[0].Layout.Crops[0].X != .1 {
		t.Fatalf("layout was not frozen: %#v", s.Resolved[0].Layout)
	}
}

func TestRenderSnapshotFreezesExplicitCensorOverride(t *testing.T) {
	settings := censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", PadMS: 25, ToneHz: 900}
	d := Document{Version: CurrentVersion, FPS: 30, Width: 640, Height: 360, Segments: []Segment{{ID: "title", Type: "title", DurationUS: 1_000_000, Text: "snapshot"}}}
	opts := RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all", Censor: &settings}
	snapshot, err := BuildRenderSnapshot(d, opts)
	if err != nil {
		t.Fatal(err)
	}
	settings.Mode, settings.PadMS, settings.ToneHz = "silence", 0, 1000
	opts.Censor.Enabled = false
	if got := snapshot.Options.Censor; got == nil || got.Mode != "tone" || !got.Enabled || got.PadMS != 25 || got.ToneHz != 900 {
		t.Fatalf("snapshot override changed after source mutation: %+v", got)
	}
}

func TestRenderSnapshotUsesTimelineClippedCaptions(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080,
		Segments: []Segment{{ID: "a", Type: "clip", StartUS: 0, DurationUS: 1_000_000}},
		Captions: []Caption{{ID: "c", SegmentID: "a", Text: "hello world", StartUS: 500_000, EndUS: 1_500_000, Words: []Word{{Text: "hello", StartUS: 600_000, EndUS: 800_000}, {Text: "world", StartUS: 1_100_000, EndUS: 1_300_000}}}},
	}
	s, err := BuildRenderSnapshot(d, RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Timeline.Captions) != 1 || len(s.Document.Captions) != 1 {
		t.Fatalf("timeline=%+v doc=%+v", s.Timeline.Captions, s.Document.Captions)
	}
	if s.Document.Captions[0].EndUS != 1_000_000 || len(s.Document.Captions[0].Words) != 1 || s.Document.Captions[0].Words[0].Text != "hello" {
		t.Fatalf("snapshot caption=%+v", s.Document.Captions[0])
	}
}

func TestRenderSnapshotFreezesMulticam(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{
		ID: "a", Type: "clip", StartUS: 0, DurationUS: 1_000_000, SourceInUS: 110_000_000, ClipStartUS: 100_000_000,
		Crops: []CameraCrop{{ID: "ben", Name: "Ben", X: 0, Y: 0, Width: 0.5, Height: 1}},
		Shots: []CameraShot{{CropID: "ben", Start: 0, End: 10}},
	}}}
	s, err := BuildRenderSnapshot(d, RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	d.Segments[0].Crops[0].X = 0.9
	d.Segments[0].Shots[0].End = 99
	d.Segments[0].ClipStartUS = 1
	r := s.Resolved[0]
	if len(r.Crops) != 1 || r.Crops[0].X != 0 || len(r.Shots) != 1 || r.Shots[0].End != 10 || r.ClipStartUS != 100_000_000 {
		t.Fatalf("multicam was not frozen: %#v", r)
	}
}

func TestRenderSnapshotCapturesBothTomorrowWeightsAndCanonicalTitleText(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1080, Height: 1920, Segments: []Segment{{ID: "title", Type: "title", Text: "Hello", DurationUS: 1000000}}, Captions: []Caption{{ID: "cap", SegmentID: "title", Text: "Bold", StartUS: 0, EndUS: 1000000, Style: CaptionStyle{Font: "Tomorrow", Bold: true}}}}
	s, err := BuildRenderSnapshot(d, RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
	if err != nil {
		t.Fatal(err)
	}
	weights := map[string]bool{}
	for _, f := range s.Fonts {
		if f.Family == "Tomorrow" {
			weights[f.Hash] = len(f.Data) > 0
		}
	}
	if len(weights) != 2 {
		t.Fatalf("missing regular or bold face: count=%d", len(weights))
	}
	if s.Resolved[0].Text != "Hello" {
		t.Fatal("canonical title text lost")
	}
	compiled, err := CompileRenderSnapshot(s)
	if err != nil || compiled[0]["text"] != "Hello" {
		t.Fatalf("compiled title lost: %+v %v", compiled, err)
	}
}
