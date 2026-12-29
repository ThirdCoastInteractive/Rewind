package youtube

import (
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestKCAutomationRejectsImplicitAndBlurredLayouts(t *testing.T) {
	doc := stitch.Document{Width: 1080, Height: 1920, Segments: []stitch.Segment{{ID: "beat", Type: "video"}}}
	if ValidateShortsLayout(doc) == nil {
		t.Fatal("accepted missing layout")
	}
	doc.Segments[0].Layout = stitch.DefaultTeaserLayout()
	if ValidateShortsLayout(doc) == nil {
		t.Fatal("accepted blurred fallback")
	}
	doc.Segments[0].Layout = &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Crops: []stitch.TeaserCrop{
		{X: 0, Y: 0, Width: .5, Height: 1, Name: "PPP"},
		{X: .5, Y: 0, Width: .5, Height: 1, Name: "Andy"},
	}}
	if err := ValidateShortsLayout(doc); err != nil {
		t.Fatal(err)
	}
	doc.Segments = append(doc.Segments, stitch.Segment{ID: "later-scene", Type: "video"})
	if ValidateShortsLayout(doc) == nil {
		t.Fatal("only checked the first scene")
	}
}
