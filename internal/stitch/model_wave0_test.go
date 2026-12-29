package stitch

import (
	"strings"
	"testing"
)

func TestFadeBlackOverlapAndLegacy(t *testing.T) {
	d := baseDoc()
	d.Segments = []Segment{
		{ID: "a", Type: "clip", DurationUS: 2_000_000, StartUS: 0},
		{ID: "b", Type: "clip", DurationUS: 2_000_000, StartUS: 1_500_000, Transition: &Transition{Kind: TransitionFadeBlack, DurationUS: 500_000}},
	}
	if err := Validate(d); err != nil {
		t.Fatalf("legacy fade_black overlap: %v", err)
	}
	d.Segments[1].StartUS = 1_000_000
	d.Segments[1].Transition = &Transition{Kind: TransitionFadeBlack, DurationUS: 500_000, OutUS: 200_000, InUS: 300_000}
	if err := Validate(d); err == nil || !strings.Contains(err.Error(), "500000") || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("expected named overlap, got %v", err)
	}
	d.Segments[1].StartUS = 1_500_000
	if err := Validate(d); err != nil {
		t.Fatalf("split fade_black overlap: %v", err)
	}
	if d.Segments[1].Transition.SpanUS() != 500_000 || d.Segments[1].Transition.FadeOutUS() != 200_000 || d.Segments[1].Transition.FadeInUS() != 300_000 {
		t.Fatalf("lengths: %#v", d.Segments[1].Transition)
	}
}

func TestSegmentLookAndSpeed(t *testing.T) {
	d := baseDoc()
	d.Segments[0].Look = &PictureLook{Preset: "grayscale"}
	d.Segments[0].Speed = 1.5
	if err := Validate(d); err != nil {
		t.Fatal(err)
	}
	d.Segments[0].Type = "title"
	if err := Validate(d); err == nil || !strings.Contains(err.Error(), "look") {
		t.Fatalf("title look: %v", err)
	}
	d = baseDoc()
	d.Segments[0].Look = &PictureLook{Preset: "cinema"}
	if err := Validate(d); err == nil || !strings.Contains(err.Error(), "look must be") {
		t.Fatalf("bad preset: %v", err)
	}
	d = baseDoc()
	d.Segments[0].Speed = 0.1
	if err := Validate(d); err == nil || !strings.Contains(err.Error(), "speed") {
		t.Fatalf("speed: %v", err)
	}
	if got := TransitionKinds(); !contains(got, "pixelize") || !contains(got, "zoomin") || got[0] != "fade" {
		t.Fatalf("kinds: %v", got)
	}
	if got := PictureLookPresets(); len(got) != 10 || got[1] != "grayscale" {
		t.Fatalf("presets: %v", got)
	}
}
