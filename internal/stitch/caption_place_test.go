package stitch

import "testing"

func TestPlaceCaptionAnchorPresets(t *testing.T) {
	x, y, err := PlaceCaptionAnchor(1080, 1920, CaptionPositionSeam, 64)
	if err != nil || x != 540 || y != 960 {
		t.Fatalf("seam x=%v y=%v err=%v", x, y, err)
	}
	x, y, err = PlaceCaptionAnchor(1080, 1920, "center", 64)
	if err != nil || x != 540 || y != 960 {
		t.Fatalf("center x=%v y=%v err=%v", x, y, err)
	}
	_, y, err = PlaceCaptionAnchor(1080, 1920, "lower_third", 64)
	if err != nil || y < 1700 || y > 1760 {
		t.Fatalf("lower third y=%v err=%v", y, err)
	}
	_, y, err = PlaceCaptionAnchor(1080, 1920, "top", 64)
	if err != nil || y <= 0 || y >= 960 {
		t.Fatalf("top y=%v err=%v", y, err)
	}
	if _, _, err = PlaceCaptionAnchor(1080, 1920, "face", 64); err == nil {
		t.Fatal("unknown preset accepted")
	}
}

func TestHeavyOutlineScalesFrom1080(t *testing.T) {
	if HeavyOutlineWidth(1080) != 8 {
		t.Fatalf("1080 outline %v", HeavyOutlineWidth(1080))
	}
	if HeavyOutlineWidth(1920) != 14 {
		t.Fatalf("1920 outline %v", HeavyOutlineWidth(1920))
	}
	if HeavyOutlineWidth(0) != 8 {
		t.Fatalf("fallback outline %v", HeavyOutlineWidth(0))
	}
}

func TestCaptionCenterAlignmentIsTheSeamOnly(t *testing.T) {
	if !CaptionUsesCenterAlignment(1920, 960) {
		t.Fatal("seam should be centered")
	}
	if CaptionUsesCenterAlignment(1920, 1728) || CaptionUsesCenterAlignment(1920, 0) {
		t.Fatal("lower third or unset y was treated as the seam")
	}
}

func TestPortraitStackedTwoPane(t *testing.T) {
	stacked := Document{Width: 1080, Height: 1920, Segments: []Segment{{Layout: &TeaserLayout{Mode: TeaserLayoutTwoSpeakers}}}}
	if !portraitStackedTwoPane(stacked) {
		t.Fatal("portrait two_speakers should use the seam")
	}
	landscape := Document{Width: 1920, Height: 1080, Segments: []Segment{{Layout: &TeaserLayout{Mode: TeaserLayoutTwoSpeakers}}}}
	if portraitStackedTwoPane(landscape) {
		t.Fatal("landscape kept a seam default")
	}
	single := Document{Width: 1080, Height: 1920, Segments: []Segment{{Layout: &TeaserLayout{Mode: TeaserLayoutSingleSpeaker}}}}
	if portraitStackedTwoPane(single) {
		t.Fatal("single pane used the seam")
	}
	hosts := Document{Width: 1080, Height: 1920, Segments: []Segment{{Layout: &TeaserLayout{Mode: TeaserLayoutScreenHosts}}}}
	if portraitStackedTwoPane(hosts) {
		t.Fatal("screen_hosts used the two-pane seam")
	}
}
