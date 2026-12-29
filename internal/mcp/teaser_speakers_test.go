package mcp

import (
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStaticBottomSpeakerIssueFlagsOneCropAcrossTwoSpeakers(t *testing.T) {
	seg := stitch.Segment{
		ID: "teaser-segment-1", DurationUS: 10_000_000, SourceInUS: 0,
		Layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Crops: []stitch.TeaserCrop{{X: 0.2, Y: 0.6, Width: 0.3, Height: 0.3}, {X: 0.2, Y: 0.6, Width: 0.3, Height: 0.3, Name: "host"}}},
	}
	turns := []analysistimeline.Turn{{Start: 0, End: 4, Speaker: "speaker_0"}, {Start: 4, End: 9, Speaker: "speaker_1"}}
	issue, ok := staticBottomSpeakerIssue(seg, turns, map[string]speakeridentity.Identity{
		"speaker_0": {PersonID: "person-a"},
		"speaker_1": {PersonID: "person-b"},
	})
	if !ok || !strings.Contains(issue["message"].(string), "bottom pane stays on one crop") {
		t.Fatalf("issue=%v ok=%v", issue, ok)
	}
	if issue["severity"] != "warning" {
		t.Fatalf("linked people severity=%v", issue["severity"])
	}
	if _, ok = staticBottomSpeakerIssue(seg, turns, map[string]speakeridentity.Identity{
		"speaker_0": {PersonID: "same-person"},
		"speaker_1": {PersonID: "same-person"},
	}); ok {
		t.Fatal("two diarization labels for one linked person were counted as two people")
	}
	issue, ok = staticBottomSpeakerIssue(seg, append(turns, analysistimeline.Turn{Start: 1, End: 3, Speaker: "raw-third"}), map[string]speakeridentity.Identity{
		"speaker_0": {PersonID: "person-a"}, "speaker_1": {PersonID: "person-b"},
	})
	if !ok || issue["severity"] != "warning" {
		t.Fatalf("an unrelated raw speaker must not downgrade a linked pair: %#v, %v", issue, ok)
	}
	issue, ok = staticBottomSpeakerIssue(seg, turns, nil)
	if !ok || issue["severity"] != "hint" {
		t.Fatalf("unlinked speaker labels should be a hint: issue=%v ok=%v", issue, ok)
	}
	seg.Shots = []stitch.CameraShot{{CropID: "a", Start: 0, End: 5}, {CropID: "b", Start: 5, End: 10}}
	if _, ok = staticBottomSpeakerIssue(seg, turns, nil); ok {
		t.Fatal("switching shots were flagged")
	}
	seg.Shots = nil
	seg.DurationUS = 2_000_000
	if _, ok = staticBottomSpeakerIssue(seg, turns, nil); ok {
		t.Fatal("a short segment was flagged")
	}
}

func TestStaticBottomSpeakerIssueIgnoresBriefAndMinorTurns(t *testing.T) {
	seg := stitch.Segment{
		ID: "segment", DurationUS: 10_000_000,
		Layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Crops: []stitch.TeaserCrop{{X: 0.2, Y: 0.6, Width: 0.3, Height: 0.3}, {X: 0.2, Y: 0.6, Width: 0.3, Height: 0.3}}},
	}
	turns := []analysistimeline.Turn{
		{Start: 0, End: 8, Speaker: "main"},
		{Start: 8, End: 9, Speaker: "brief"},  // exactly one second is considered
		{Start: 9, End: 9.5, Speaker: "tiny"}, // under one second is ignored
	}
	if _, ok := staticBottomSpeakerIssue(seg, turns, nil); ok {
		t.Fatal("a minor speaker label below 15% of speech was counted")
	}
}

func TestStaticBottomSpeakerIssueFollowsLayoutKeyframes(t *testing.T) {
	seg := stitch.Segment{
		ID: "keyframed", DurationUS: 10_000_000,
		Layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers,
			Crops:     []stitch.TeaserCrop{{X: 0, Y: .25, Width: .5, Height: .5}, {X: 0, Y: .25, Width: .5, Height: .5, Name: "speaker-a"}},
			Keyframes: []stitch.TeaserKeyframe{{At: 5, Crops: []stitch.TeaserCrop{{X: 0, Y: .25, Width: .5, Height: .5}, {X: .5, Y: .25, Width: .5, Height: .5, Name: "speaker-b"}}}},
		},
	}
	turns := []analysistimeline.Turn{{Start: 0, End: 5, Speaker: "speaker_0"}, {Start: 5, End: 10, Speaker: "speaker_1"}}
	if issue, ok := staticBottomSpeakerIssue(seg, turns, map[string]speakeridentity.Identity{
		"speaker_0": {PersonID: "person-a"}, "speaker_1": {PersonID: "person-b"},
	}); ok {
		t.Fatalf("speaker-following keyframes should clear the static-crop warning: %#v", issue)
	}
	// A top-pane change alone does not hide a static bottom crop.
	seg.Layout.Keyframes[0].Crops[1] = seg.Layout.Crops[1]
	seg.Layout.Keyframes[0].Crops[0].Name = "new-top"
	if issue, ok := staticBottomSpeakerIssue(seg, turns, map[string]speakeridentity.Identity{
		"speaker_0": {PersonID: "person-a"}, "speaker_1": {PersonID: "person-b"},
	}); !ok || issue["severity"] != "warning" {
		t.Fatalf("top-only change must retain warning: %#v, %v", issue, ok)
	}
}

func TestStaticBottomSpeakerIssueUsesGeometryAndMajorityDeterministically(t *testing.T) {
	seg := stitch.Segment{ID: "geometry", DurationUS: 12_000_000, Layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers,
		Crops:     []stitch.TeaserCrop{{X: 0, Y: .5, Width: .5, Height: .5}, {X: 0, Y: .5, Width: .5, Height: .5, Name: "old"}},
		Keyframes: []stitch.TeaserKeyframe{{At: 6, Crops: []stitch.TeaserCrop{{X: 0, Y: .5, Width: .5, Height: .5}, {X: 0, Y: .5, Width: .5, Height: .5, Name: "renamed"}}}},
	}}
	turns := []analysistimeline.Turn{{Start: 0, End: 6, Speaker: "a"}, {Start: 6, End: 12, Speaker: "b"}}
	identities := map[string]speakeridentity.Identity{"a": {PersonID: "person-a"}, "b": {PersonID: "person-b"}}
	if issue, ok := staticBottomSpeakerIssue(seg, turns, identities); !ok || issue["severity"] != "warning" {
		t.Fatalf("rename-only crop change should preserve warning: %#v, %v", issue, ok)
	}
	seg.Layout.Keyframes[0].Crops[1].X = .5 // actually different geometry
	if _, ok := staticBottomSpeakerIssue(seg, turns, identities); ok {
		t.Fatal("different crop geometry should not be treated as a shared static crop")
	}
	seg.Layout.Keyframes[0].Crops[1].X = 0
	turns = []analysistimeline.Turn{{Start: 0, End: 4, Speaker: "a"}, {Start: 4, End: 8, Speaker: "b"}, {Start: 8, End: 12, Speaker: "b"}}
	// Speaker a is evenly split across two crops and therefore has no crop
	// occupying a majority of their speech.
	seg.Layout.Keyframes[0].Crops[1].X = .5
	if _, ok := staticBottomSpeakerIssue(seg, turns, identities); ok {
		t.Fatal("a tied crop share should not satisfy the majority threshold")
	}
}

func TestStaticBottomSpeakerIssueGroupsMergedLabelsByDisplayName(t *testing.T) {
	seg := stitch.Segment{ID: "merged", DurationUS: 10_000_000, Layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Crops: []stitch.TeaserCrop{{X: .1, Y: .2, Width: .4, Height: .3}, {X: .1, Y: .2, Width: .4, Height: .3}}}}
	turns := []analysistimeline.Turn{{Start: 0, End: 4, Speaker: "speaker_0"}, {Start: 4, End: 9, Speaker: "speaker_1"}}
	if _, ok := staticBottomSpeakerIssue(seg, turns, map[string]speakeridentity.Identity{
		"speaker_0": {DisplayName: "Alex"}, "speaker_1": {DisplayName: "alex"},
	}); ok {
		t.Fatal("merged labels with one display identity must not count as two speakers")
	}
}

func TestStaticBottomSpeakerIssueSkipsDistinctPaneStacks(t *testing.T) {
	turns := []analysistimeline.Turn{{Start: 0, End: 4, Speaker: "speaker_0"}, {Start: 4, End: 9, Speaker: "speaker_1"}}
	linked := map[string]speakeridentity.Identity{
		"speaker_0": {PersonID: "person-a"},
		"speaker_1": {PersonID: "person-b"},
	}
	same := stitch.TeaserCrop{X: .2, Y: .6, Width: .3, Height: .3}
	hostA := stitch.TeaserCrop{X: 0, Y: .55, Width: .45, Height: .4, Name: "host_a"}
	hostB := stitch.TeaserCrop{X: .5, Y: .55, Width: .45, Height: .4, Name: "host_b"}
	cam := stitch.TeaserCrop{X: .3, Y: 0, Width: .4, Height: .3, Name: "cam"}
	screen := stitch.TeaserCrop{Width: 1, Height: 1, Name: "screen"}
	tests := []struct {
		name     string
		layout   *stitch.TeaserLayout
		raw      bool
		want     bool
		severity string
	}{
		{
			name:     "one shared crop still warns for two linked people",
			layout:   &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Crops: []stitch.TeaserCrop{same, {X: .2, Y: .6, Width: .3, Height: .3, Name: "host"}}},
			want:     true,
			severity: "warning",
		},
		{
			name:   "raw labels on one shared crop stay a hint",
			layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Crops: []stitch.TeaserCrop{same, same}},
			raw:    true,
			want:   true, severity: "hint",
		},
		{
			name:   "stacked two_speakers panes are different crops",
			layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Crops: []stitch.TeaserCrop{{Width: 1, Height: .5, Name: "cam"}, {Y: .5, Width: 1, Height: .5, Name: "screen"}}},
		},
		{
			name:   "cam on top and content below",
			layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Split: "40/60", Crops: []stitch.TeaserCrop{cam, screen}},
		},
		{
			name:   "cam_top_pip",
			layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Split: "cam_top_pip", Crops: []stitch.TeaserCrop{cam, screen}},
		},
		{
			name:   "cam_top_pip repeats one rect",
			layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Split: "cam_top_pip", Crops: []stitch.TeaserCrop{same, same}},
		},
		{
			name:   "two hosts use distinct pane crops",
			layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers, Crops: []stitch.TeaserCrop{hostA, hostB}},
		},
		{
			name: "screen_hosts with distinct host crops",
			layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutScreenHosts, Crops: []stitch.TeaserCrop{
				{Width: 1, Height: .5, Name: "screen"}, hostA, hostB,
			}},
		},
		{
			name: "screen_hosts screen differs from a repeated host crop",
			layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutScreenHosts, Crops: []stitch.TeaserCrop{
				{Width: 1, Height: .5, Name: "screen"}, same, {X: .2, Y: .6, Width: .3, Height: .3, Name: "host_b"},
			}},
		},
		{
			name: "screen_hosts every pane is the same rect",
			layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutScreenHosts, Crops: []stitch.TeaserCrop{
				same, same, {X: .2, Y: .6, Width: .3, Height: .3, Name: "host_b"},
			}},
			want: true, severity: "warning",
		},
		{
			name: "distinct stack keyframe does not move the bottom crop",
			layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers,
				Crops:     []stitch.TeaserCrop{cam, screen},
				Keyframes: []stitch.TeaserKeyframe{{At: 4, Crops: []stitch.TeaserCrop{{X: .1, Y: 0, Width: .4, Height: .3, Name: "cam"}, screen}}},
			},
		},
		{
			name: "keyframe that changes the only crop clears the warning",
			layout: &stitch.TeaserLayout{Mode: stitch.TeaserLayoutTwoSpeakers,
				Crops:     []stitch.TeaserCrop{same, {X: .2, Y: .6, Width: .3, Height: .3, Name: "speaker-a"}},
				Keyframes: []stitch.TeaserKeyframe{{At: 5, Crops: []stitch.TeaserCrop{{X: .6, Y: .6, Width: .3, Height: .3}, {X: .6, Y: .6, Width: .3, Height: .3, Name: "speaker-b"}}}},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			identities := linked
			if test.raw {
				identities = nil
			}
			seg := stitch.Segment{ID: test.name, DurationUS: 10_000_000, Layout: test.layout}
			issue, ok := staticBottomSpeakerIssue(seg, turns, identities)
			if ok != test.want {
				t.Fatalf("issue=%#v ok=%v", issue, ok)
			}
			if test.want && issue["severity"] != test.severity {
				t.Fatalf("severity=%v message=%v", issue["severity"], issue["message"])
			}
			if test.want && !strings.Contains(issue["message"].(string), "bottom pane stays on one crop") {
				t.Fatalf("message=%v", issue["message"])
			}
		})
	}
}

func TestTeaserLayoutUpscaleIssueReportsActualCropAndPaneDimensions(t *testing.T) {
	cam := stitch.TeaserCrop{Width: 352.0 / 1920, Height: 198.0 / 1080, Name: "cam"}
	seg := stitch.Segment{ID: "soft-cam", Layout: &stitch.TeaserLayout{
		Mode: stitch.TeaserLayoutTwoSpeakers, Split: "cam_top_pip",
		Crops: []stitch.TeaserCrop{cam, {Width: 1, Height: 1, Name: "screen"}},
	}}
	issues := teaserLayoutUpscaleIssues(seg, 1920, 1080, 1080, 1920)
	if len(issues) != 1 {
		t.Fatalf("issues=%#v", issues)
	}
	issue := issues[0]
	if issue["source_crop_width"] != 352 || issue["source_crop_height"] != 198 || issue["output_pane_width"] != 1080 || issue["output_pane_height"] != 608 {
		t.Fatalf("diagnostic dimensions=%#v", issue)
	}
	if issue["upscale_factor"] != 3.1 || !strings.Contains(issue["message"].(string), "source crop 352×198") {
		t.Fatalf("upscale diagnostic=%#v", issue)
	}
}

func TestCreateTeaserRejectsUnknownBottom(t *testing.T) {
	ctx := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:write"}})
	_, _, err := createTeaser(nil)(ctx, nil, &createTeaserArgs{OperationKey: "teaser-bottom", Bottom: "face"})
	if err == nil || !strings.Contains(err.Error(), "active_speaker") {
		t.Fatal(err)
	}
}

func TestTagPersonRequiresAName(t *testing.T) {
	ctx := withToken(context.Background(), &db.APIToken{Scopes: []string{"mcp:write"}})
	_, _, err := tagPerson(nil)(ctx, nil, &tagPersonArgs{VideoID: "11111111-1111-1111-1111-111111111111", SpeakerID: "speaker_0"})
	if err == nil || !strings.Contains(err.Error(), "person_id or name") {
		t.Fatal(err)
	}
}
