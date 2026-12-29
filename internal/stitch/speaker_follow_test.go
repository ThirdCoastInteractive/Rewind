package stitch

import (
	"strings"
	"testing"
)

func TestSplitSegmentCopiesLayoutAndKeepsOrder(t *testing.T) {
	layout := &TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Split: "60/40", Fit: "contain", Crops: []TeaserCrop{{Name: "screen", X: 0, Y: 0, Width: 1, Height: 0.6}, {Name: "host", X: 0, Y: 0.6, Width: 1, Height: 0.4}}}
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1080, Height: 1920, Segments: []Segment{
		{ID: "s", Type: "video", StartUS: 0, SourceInUS: 1_000_000, DurationUS: 10_000_000, Layout: layout, Crops: []CameraCrop{{ID: "c", Name: "Warski cam", X: 0, Y: 0, Width: 0.5, Height: 0.5}}, Shots: []CameraShot{{CropID: "c", Start: 0, End: 10}}},
		{ID: "after", Type: "video", StartUS: 10_000_000, DurationUS: 1_000_000},
	}, TimingLinks: []Group{{ID: "g", Members: []string{"s", "after"}}}}
	out, _, err := Apply(d, []Operation{{Type: "split_segment", TargetID: "s", DeltaUS: 4_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Segments) != 3 || out.Segments[0].ID != "s" || out.Segments[2].ID != "after" {
		t.Fatalf("order %#v", out.Segments)
	}
	right := out.Segments[1]
	if right.ID == "s" || right.ID == "" {
		t.Fatalf("right id %q", right.ID)
	}
	if out.Segments[0].DurationUS+right.DurationUS != 10_000_000 || right.StartUS != 4_000_000 || right.SourceInUS != 5_000_000 {
		t.Fatalf("timing left=%d right=%+v", out.Segments[0].DurationUS, right)
	}
	if out.Segments[0].Layout == nil || right.Layout == nil || out.Segments[0].Layout == right.Layout {
		t.Fatal("layout pointers were not independent")
	}
	right.Layout.Mode = "changed"
	right.Crops[0].X = 0.2
	if out.Segments[0].Layout.Mode != TeaserLayoutTwoSpeakers || out.Segments[0].Crops[0].X != 0 {
		t.Fatalf("original changed %+v %+v", out.Segments[0].Layout, out.Segments[0].Crops)
	}
	if len(out.TimingLinks) != 1 || !contains(out.TimingLinks[0].Members, "s") || !contains(out.TimingLinks[0].Members, right.ID) {
		t.Fatalf("links %#v", out.TimingLinks)
	}
}

func TestFollowSpeakersUsesTwoShotAndMinLength(t *testing.T) {
	crops := []CameraCrop{
		{ID: "w", Name: "Warski", X: 0, Y: 0, Width: 0.5, Height: 0.5},
		{ID: "p", Name: "PPP", X: 0.5, Y: 0, Width: 0.5, Height: 0.5},
		{ID: "both", Name: "two_shot", X: 0, Y: 0, Width: 1, Height: 1},
	}
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1080, Height: 1920, Segments: []Segment{{ID: "s", Type: "video", DurationUS: 8_000_000, Crops: crops}}}
	out, _, err := Apply(d, []Operation{{Type: "follow_speakers", TargetID: "s", Turns: []FollowTurn{
		{Start: 0, End: 4, Speaker: "Warski"},
		{Start: 1, End: 5, Speaker: "PPP"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	shots := out.Segments[0].Shots
	if len(shots) != 3 {
		t.Fatalf("shots %#v", shots)
	}
	if shots[0].CropID != "w" || shots[0].Start != 0 || shots[0].End != 1.5 {
		t.Fatalf("first %#v", shots[0])
	}
	if shots[1].CropID != "both" || shots[1].Start != 1.5 || shots[1].End != 3.5 {
		t.Fatalf("overlap %#v", shots[1])
	}
	if shots[2].CropID != "p" || shots[2].Start != 3.5 || shots[2].End != 5 {
		t.Fatalf("last %#v", shots[2])
	}
	for _, shot := range shots {
		if shot.End-shot.Start < 1.5-1e-9 {
			t.Fatalf("short shot %#v", shot)
		}
	}
}

func TestFollowSpeakersKeepsActiveShotWithoutTwoShot(t *testing.T) {
	crops := []CameraCrop{
		{ID: "w", Name: "Warski", X: 0, Y: 0, Width: 0.5, Height: 0.5},
		{ID: "p", Name: "PPP", X: 0.5, Y: 0, Width: 0.5, Height: 0.5},
	}
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1080, Height: 1920, Segments: []Segment{{ID: "s", Type: "video", DurationUS: 8_000_000}}}
	out, _, err := Apply(d, []Operation{{Type: "follow_speakers", TargetID: "s", Crops: crops, Turns: []FollowTurn{
		{Start: 0, End: 4, Speaker: "Warski"},
		{Start: 2, End: 6, Speaker: "PPP"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	shots := out.Segments[0].Shots
	if len(out.Segments[0].Crops) != 2 || len(shots) != 2 {
		t.Fatalf("crops %d shots %#v", len(out.Segments[0].Crops), shots)
	}
	if shots[0].CropID != "w" || shots[0].Start != 0 || shots[0].End != 4 || shots[1].CropID != "p" || shots[1].Start != 4 || shots[1].End != 6 {
		t.Fatalf("shots %#v", shots)
	}
}

func TestFollowSpeakersShortRangeIsOneShot(t *testing.T) {
	crops := []CameraCrop{{ID: "w", Name: "Warski", X: 0, Y: 0, Width: 0.5, Height: 0.5}}
	shots := buildFollowShots([]FollowTurn{{Start: 0, End: 0.4, Speaker: "Warski"}}, crops, 1.5)
	if len(shots) != 1 || shots[0].Start != 0 || shots[0].End != 0.4 || shots[0].CropID != "w" {
		t.Fatalf("%#v", shots)
	}
}

func TestSetSegmentMulticamResolvesCropNameAndInlineCrop(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1080, Height: 1920, Segments: []Segment{{ID: "s", Type: "video", DurationUS: 5_000_000}}}
	inline := CameraCrop{Name: "screen", X: 0, Y: 0, Width: 1, Height: 1}
	out, _, err := Apply(d, []Operation{{Type: "set_segment_multicam", TargetID: "s", Crops: []CameraCrop{
		{ID: "cam", Name: "Warski cam", X: 0, Y: 0, Width: 0.4, Height: 0.4},
	}, Shots: []CameraShot{
		{CropName: "Warski cam", Start: 0, End: 2},
		{Crop: &inline, Start: 2, End: 4},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	seg := out.Segments[0]
	if len(seg.Crops) != 2 || len(seg.Shots) != 2 {
		t.Fatalf("crops %#v shots %#v", seg.Crops, seg.Shots)
	}
	if seg.Shots[0].CropID != "cam" {
		t.Fatalf("name resolve %#v", seg.Shots[0])
	}
	if seg.Shots[1].CropID == "" || seg.Shots[1].CropID == "cam" || seg.Shots[1].Crop != nil {
		t.Fatalf("inline %#v", seg.Shots[1])
	}
	if seg.Crops[1].ID != seg.Shots[1].CropID || seg.Crops[1].Name != "screen" {
		t.Fatalf("stored crop %#v", seg.Crops[1])
	}
	if _, _, err = Apply(d, []Operation{{Type: "set_segment_multicam", TargetID: "s", Crops: seg.Crops[:1], Shots: []CameraShot{{CropName: "missing", Start: 0, End: 1}}}}); err == nil {
		t.Fatal("unknown crop name was accepted")
	}
}

func TestActiveSpeakerShotsNeedsANamedCropPerSpeaker(t *testing.T) {
	layout := &TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Crops: []TeaserCrop{
		{X: 0, Y: 0, Width: 1, Height: 0.5, Name: "speaker_0"},
		{X: 0, Y: 0.5, Width: 1, Height: 0.5, Name: "speaker_1"},
	}}
	turns := []FollowTurn{{Start: 0, End: 4, Speaker: "speaker_0"}, {Start: 4, End: 8, Speaker: "speaker_1"}}
	crops, shots, missing, err := ActiveSpeakerShots(layout, turns, 1.5)
	if err != nil || len(missing) != 0 || len(crops) != 2 || len(shots) == 0 {
		t.Fatalf("crops=%d shots=%d missing=%v err=%v", len(crops), len(shots), missing, err)
	}
	unnamed := &TeaserLayout{Mode: TeaserLayoutTwoSpeakers, Crops: []TeaserCrop{
		{X: 0, Y: 0, Width: 1, Height: 0.5, Name: "host"},
		{X: 0, Y: 0.5, Width: 1, Height: 0.5},
	}}
	_, shots, missing, err = ActiveSpeakerShots(unnamed, turns, 1.5)
	if err != nil || len(shots) != 0 || len(missing) != 2 || missing[0] != "speaker_0" || missing[1] != "speaker_1" {
		t.Fatalf("missing=%v shots=%d err=%v", missing, len(shots), err)
	}
}

func TestOperationCatalogListsFollowSpeakers(t *testing.T) {
	names := OperationNames()
	if !strings.Contains(names, "follow_speakers") || !strings.Contains(names, "split_segment") || !strings.Contains(names, "set_title") {
		t.Fatal(names)
	}
}
