package stitch

import (
	"fmt"
	"testing"

	"thirdcoast.systems/rewind/internal/poster"
)

func TestTeaserSafeDefaultStack916(t *testing.T) {
	d := styledStack916(t)
	c := d.Captions[0]
	if c.Style.X != 540 || c.Style.Y != 960 || c.Style.FontSize != 64 {
		t.Fatalf("default stack916 anchor = (%v,%v) size %v", c.Style.X, c.Style.Y, c.Style.FontSize)
	}
	box := teaserCaptionBox(c)
	bottom, right := poster.NoGoHits(box)
	if bottom || right {
		t.Fatalf("default caption box %v enters no-go bottom=%v right=%v", box, bottom, right)
	}
	t.Run(fmt.Sprintf("caption_%.4f_%.4f_%.4f_%.4f", box[0], box[1], box[2], box[3]), func(t *testing.T) {
		report := CheckTeaserSafeZone(d, true, nil)
		if !report.OK || len(report.Shots) != 1 || !report.Shots[0].OK || len(report.Shots[0].Problems) != 0 {
			t.Fatalf("default stack916 should pass, caption %v: %+v", box, report)
		}
		if report.Shots[0].Start != 2 || report.Shots[0].End != 6 {
			t.Fatalf("shot time %v-%v", report.Shots[0].Start, report.Shots[0].End)
		}
		if len(report.Warnings) != 0 {
			t.Fatalf("warnings %v", report.Warnings)
		}
	})
}

func TestTeaserSafeCaptionBottom(t *testing.T) {
	d := styledStack916(t)
	d.Captions[0].Style.Y = 1700
	d.Captions[0].Style.SafeArea = false
	report := CheckTeaserSafeZone(d, false, nil)
	if report.OK || len(report.Shots) != 1 || report.Shots[0].OK {
		t.Fatalf("bottom caption should fail: %+v", report)
	}
	hit := report.Shots[0]
	if hit.Start != 2 || hit.End != 6 {
		t.Fatalf("shot time %v-%v", hit.Start, hit.End)
	}
	found := false
	for _, p := range hit.Problems {
		if p.Layer == "cap" && p.Kind == "bottom" {
			found = true
			if p.Box[1]+p.Box[3] <= poster.BottomNoGoY {
				t.Fatalf("problem box %v is not in the bottom zone", p.Box)
			}
		}
	}
	if !found {
		t.Fatalf("shot problems did not name caption layer cap: %+v", hit.Problems)
	}
}

func TestTeaserSafeFaces(t *testing.T) {
	d := Document{
		Version: 1, FPS: 30, Width: 1080, Height: 1920,
		Segments: []Segment{{
			ID: "a", Type: "clip", StartUS: 0, DurationUS: 3_000_000,
			Layout: &TeaserLayout{Mode: TeaserLayoutSingleSpeaker, Crops: []TeaserCrop{{Width: 1, Height: 1}}},
		}},
	}
	face := [4]float64{400, 1600, 80, 80}
	off := CheckTeaserSafeZone(d, false, [][4]float64{face})
	if !off.OK || len(off.Shots) != 1 || len(off.Shots[0].Problems) != 0 {
		t.Fatalf("unchecked faces must not fail: %+v", off)
	}
	for _, w := range off.Warnings {
		if w == "faces_unchecked" {
			t.Fatal("faces_unchecked is the caller's warning")
		}
	}
	on := CheckTeaserSafeZone(d, true, [][4]float64{face})
	if on.OK || len(on.Shots) != 1 || on.Shots[0].OK {
		t.Fatalf("face in the bottom 25%% should fail: %+v", on)
	}
	if len(on.Shots[0].Problems) != 1 || on.Shots[0].Problems[0].Kind != "face" || on.Shots[0].Problems[0].Layer != "face:0" {
		t.Fatalf("face problem: %+v", on.Shots[0].Problems)
	}
}

func TestTeaserSafeFaceOnFillerOnly(t *testing.T) {
	d := styledStack916(t)
	face := [4]float64{200, 1500, 60, 60}
	report := CheckTeaserSafeZone(d, true, [][4]float64{face})
	if !report.OK || len(report.Shots[0].Problems) != 0 {
		t.Fatalf("face on the filler strip should be ignored: %+v", report)
	}
}

func TestTeaserSafeOverlayBothZones(t *testing.T) {
	d := Document{
		Version: 1, FPS: 30, Width: 1080, Height: 1920,
		Segments: []Segment{{ID: "a", Type: "clip", StartUS: 0, DurationUS: 2_000_000}},
		Overlays: []Overlay{{
			ID: "bug", Kind: "rectangle", StartUS: 0, EndUS: 1_000_000,
			X: 1000, Y: 1600, Width: 40, Height: 30, Visible: true, Opacity: 1,
		}},
	}
	report := CheckTeaserSafeZone(d, false, nil)
	if report.OK || len(report.Shots) != 1 {
		t.Fatalf("overlay should fail: %+v", report)
	}
	got := map[string]bool{}
	for _, p := range report.Shots[0].Problems {
		if p.Layer != "bug" {
			t.Fatalf("layer %q", p.Layer)
		}
		got[p.Kind] = true
		if p.Box != [4]float64{1000, 1600, 40, 30} {
			t.Fatalf("box %v", p.Box)
		}
	}
	if !got["bottom"] || !got["right"] || len(report.Shots[0].Problems) != 2 {
		t.Fatalf("want bottom and right: %+v", report.Shots[0].Problems)
	}
}

func TestTeaserSafeKeyframeShotTime(t *testing.T) {
	crops, err := TwoPaneSplitCrops("50/50")
	if err != nil {
		t.Fatal(err)
	}
	d := Document{
		Version: 1, FPS: 30, Width: 1080, Height: 1920,
		Segments: []Segment{{
			ID: "a", Type: "clip", StartUS: 1_000_000, DurationUS: 5_000_000,
			Layout: &TeaserLayout{
				Mode: TeaserLayoutTwoSpeakers, Split: "50/50", Crops: crops,
				Keyframes: []TeaserKeyframe{{At: 2, Split: "50/50", Crops: crops}},
			},
		}},
		Captions: []Caption{{
			ID: "late", SegmentID: "a", Text: "hello",
			StartUS: 4_000_000, EndUS: 5_000_000,
			Style: CaptionStyle{X: 540, Y: 1700, FontSize: 64},
		}},
	}
	report := CheckTeaserSafeZone(d, false, nil)
	if len(report.Shots) != 2 || report.OK {
		t.Fatalf("shots: %+v", report)
	}
	if report.Shots[0].Start != 1 || report.Shots[0].End != 3 || !report.Shots[0].OK || len(report.Shots[0].Problems) != 0 {
		t.Fatalf("opening shot: %+v", report.Shots[0])
	}
	if report.Shots[1].Start != 3 || report.Shots[1].End != 6 || report.Shots[1].OK {
		t.Fatalf("later shot: %+v", report.Shots[1])
	}
	if len(report.Shots[1].Problems) != 1 || report.Shots[1].Problems[0].Layer != "late" || report.Shots[1].Problems[0].Kind != "bottom" {
		t.Fatalf("later problems: %+v", report.Shots[1].Problems)
	}
}

func styledStack916(t *testing.T) Document {
	t.Helper()
	crops, err := TwoPaneSplitCrops("75/25")
	if err != nil {
		t.Fatal(err)
	}
	d := Document{
		Version: 1, FPS: 30, Width: poster.FrameW, Height: poster.FrameH,
		Segments: []Segment{{
			ID: "a", Type: "clip", StartUS: 2_000_000, DurationUS: 4_000_000,
			Layout: &TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Split: "75/25", Crops: crops},
		}},
		Captions: []Caption{{
			ID: "cap", SegmentID: "a", Text: "hello", StartUS: 2_000_000, EndUS: 5_000_000,
		}},
	}
	styled, err := StyleTeaserCaptions(d, TeaserCaptionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(styled.Captions) != 1 || styled.Captions[0].ID != "cap" || styled.Captions[0].Text != "hello" {
		t.Fatalf("styled captions: %+v", styled.Captions)
	}
	d.Captions = styled.Captions
	return d
}

func teaserCaptionBox(c Caption) [4]float64 {
	fs := c.Style.FontSize
	bw := float64(len([]rune(c.Text))) * fs * 0.6
	bh := fs * 1.2
	return [4]float64{c.Style.X - bw/2, c.Style.Y - bh/2, bw, bh}
}
