package ffmpeg

import (
	"strings"
	"testing"
	"time"

	"thirdcoast.systems/rewind/pkg/utils/crops"
)

func TestStitchCensorDuckChainIsNotWrapped(t *testing.T) {
	chain := "volume=0:enable='between(t\\,0\\,1)',volume=0:enable='between(t\\,2\\,3)'"
	cmd := StitchCommandFPS([]Segment{{
		Type: SegmentClip, Input: "input.mp4", Duration: 4 * time.Second, HasAudio: true,
		CensorBed: "bed.wav", CensorEnable: chain,
	}}, nil, "out.mp4", nil, nil, 1920, 1080, 30)
	args := strings.Join(cmd.Build(), " ")
	if strings.Contains(args, "volume=0:enable='volume=") || strings.Count(args, "volume=0:enable=") != 2 {
		t.Fatalf("%s", args)
	}
}

func TestStitchCensorBedIsOneExtraInput(t *testing.T) {
	cmd := StitchCommandFPS([]Segment{{
		Type:         SegmentClip,
		Input:        "input.mp4",
		Start:        time.Second,
		Duration:     2 * time.Second,
		HasAudio:     true,
		CensorBed:    "bed.wav",
		CensorEnable: `between(t\,0.100\,0.400)`,
	}}, nil, "out.mp4", nil, nil, 1920, 1080, 30)
	args := strings.Join(cmd.Build(), " ")
	if !strings.Contains(args, "-i bed.wav") {
		t.Fatalf("missing bed input: %s", args)
	}
	if !strings.Contains(args, "amix=inputs=2:duration=first:normalize=0") {
		t.Fatalf("missing mix: %s", args)
	}
	if strings.Count(args, "-i bed.wav") != 1 {
		t.Fatalf("bed input should be added once: %s", args)
	}
}

func TestStitchQuantizesCanonicalFrameDurationsWithoutLosingFrames(t *testing.T) {
	cmd := StitchCommandFPSStrict([]Segment{
		{Type: SegmentClip, Input: "canonical-a.mp4", Duration: 391333333 * time.Microsecond, HasAudio: true},
		{Type: SegmentClip, Input: "canonical-b.mp4", Duration: 442800000 * time.Microsecond, HasAudio: true},
		{Type: SegmentClip, Input: "canonical-c.mp4", Duration: 139900000 * time.Microsecond, HasAudio: true},
	}, nil, "out.mp4", nil, nil, 1920, 1080, 30)
	joined := strings.Join(cmd.Build(), " ")
	for _, want := range []string{
		"atrim=end=391.333333333",
		"atrim=end=442.800000000",
		"atrim=end=139.900000000",
		"trim=end_frame=11740",
		"trim=end_frame=13284",
		"trim=end_frame=4197",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("frame-snapped duration missing %q: %s", want, joined)
		}
	}
}

func TestStitchQuantizationKeepsFloorForPartialFrames(t *testing.T) {
	cmd := StitchCommandFPSStrict([]Segment{{
		Type: SegmentClip, Input: "partial.mp4", Duration: 1009900 * time.Microsecond, HasAudio: true,
	}}, nil, "out.mp4", nil, nil, 1920, 1080, 30)
	joined := strings.Join(cmd.Build(), " ")
	if !strings.Contains(joined, "atrim=end=1.000000") || !strings.Contains(joined, "trim=end_frame=30") {
		t.Fatalf("partial frame should be truncated: %s", joined)
	}
}

func TestStitchFrameCommandUsesVideoOnlyGraphAndOneFrameOutput(t *testing.T) {
	cmd := StitchFrameCommandFPSStrict([]Segment{
		{Type: SegmentClip, Input: "first.mp4", Start: time.Second, Duration: 2 * time.Second, HasAudio: true},
		{Type: SegmentClip, Input: "second.mp4", Duration: 2 * time.Second, HasAudio: false},
	}, []*Transition{nil, {Type: "fade", Duration: 500 * time.Millisecond}}, "frame.png", []string{"hflip"}, 320, 180, 24, 750*time.Millisecond)
	args := cmd.Build()
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "anullsrc") || strings.Contains(joined, "acrossfade") || strings.Contains(joined, "atrim") {
		t.Fatalf("frame graph contains audio work: %s", joined)
	}
	for _, want := range []string{"-ss 1.000 -t 2.000 -i first.mp4", "-ss 0.000 -t 2.000 -i second.mp4", "xfade=transition=fade", "hflip", "-ss 0.750", "-frames:v 1", "-an", "-c:v png", "frame.png"} {
		if !strings.Contains(joined, want) {
			t.Errorf("frame command missing %q: %s", want, joined)
		}
	}
	if strings.Count(joined, "-map") != 1 {
		t.Fatalf("frame command should map only video: %s", joined)
	}
}

func TestStitchSegmentLookStaysOnOneChain(t *testing.T) {
	cmd := StitchCommandFPS([]Segment{
		{Type: SegmentClip, Input: "gray.mp4", Duration: time.Second, HasAudio: true, VideoFilters: []string{"hue=s=0"}},
		{Type: SegmentClip, Input: "color.mp4", Duration: time.Second, HasAudio: true},
	}, nil, "out.mp4", nil, nil, 160, 90, 24)
	joined := strings.Join(cmd.Build(), " ")
	if strings.Count(joined, "hue=s=0") != 1 {
		t.Fatalf("grayscale should grade one segment, got %s", joined)
	}
	next := joined[strings.Index(joined, "[1:v]"):]
	end := strings.Index(next, "[v1]")
	if end < 0 || strings.Contains(next[:end], "hue=s=0") {
		t.Fatalf("neighbor chain was graded: %s", joined)
	}
}

func TestFadeBlackEqualHalvesUseTheSumAndLegacyKeepsTheOverlap(t *testing.T) {
	segments := []Segment{
		{Type: SegmentClip, Input: "a.mp4", Duration: 2 * time.Second, HasAudio: true},
		{Type: SegmentClip, Input: "b.mp4", Duration: 2 * time.Second, HasAudio: true},
	}
	sum := StitchCommandFPSStrict(segments, []*Transition{nil, {Type: "fade_black", Duration: time.Second, Out: 500 * time.Millisecond, In: 500 * time.Millisecond}}, "out.mp4", nil, nil, 320, 180, 24)
	sumGraph := strings.Join(sum.Build(), " ")
	if !strings.Contains(sumGraph, "xfade=transition=fadeblack:duration=1.000000:offset=1.000000") || !strings.Contains(sumGraph, "acrossfade=d=1.000000") {
		t.Fatalf("equal halves should xfade for the sum: %s", sumGraph)
	}
	legacy := StitchCommandFPSStrict(segments, []*Transition{nil, {Type: "fade_black", Duration: 500 * time.Millisecond}}, "out.mp4", nil, nil, 320, 180, 24)
	legacyGraph := strings.Join(legacy.Build(), " ")
	if !strings.Contains(legacyGraph, "xfade=transition=fadeblack:duration=0.500000:offset=1.500000") {
		t.Fatalf("legacy fade_black should keep the overlap: %s", legacyGraph)
	}
	if strings.Contains(legacyGraph, "duration=1.000000") {
		t.Fatalf("legacy overlap was doubled: %s", legacyGraph)
	}
}

func TestFadeBlackUnequalHalvesDoNotUseXfade(t *testing.T) {
	cmd := StitchCommandFPSStrict([]Segment{
		{Type: SegmentClip, Input: "a.mp4", Duration: time.Second, HasAudio: true},
		{Type: SegmentClip, Input: "b.mp4", Duration: time.Second, HasAudio: true},
	}, []*Transition{nil, {Type: "fade_black", Duration: 800 * time.Millisecond, Out: 300 * time.Millisecond, In: 500 * time.Millisecond}}, "out.mp4", nil, nil, 160, 90, 24)
	joined := strings.Join(cmd.Build(), " ")
	if strings.Contains(joined, "xfade=transition=fadeblack") {
		t.Fatalf("unequal fade_black used xfade: %s", joined)
	}
	for _, want := range []string{"fade=t=out:st=0.200000:d=0.300000", "fade=t=in:st=0:d=0.500000", "afade=t=out:st=0.200000:d=0.300000", "afade=t=in:st=0:d=0.500000"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("dip graph missing %s: %s", want, joined)
		}
	}
}

func TestLeadingFadeInDoesNotUseXfade(t *testing.T) {
	cmd := StitchCommandFPSStrict([]Segment{
		{Type: SegmentClip, Input: "a.mp4", Duration: time.Second, HasAudio: true},
		{Type: SegmentClip, Input: "b.mp4", Duration: time.Second, HasAudio: true},
	}, []*Transition{{Type: "fade", In: 400 * time.Millisecond}, nil}, "out.mp4", nil, nil, 160, 90, 12)
	joined := strings.Join(cmd.Build(), " ")
	if strings.Contains(joined, "xfade=") {
		t.Fatalf("leading fade-in emitted xfade: %s", joined)
	}
	if !strings.Contains(joined, "fade=t=in:st=0:d=0.400000") || !strings.Contains(joined, "afade=t=in:st=0:d=0.400000") {
		t.Fatalf("leading fade-in missing: %s", joined)
	}
}

func TestPreparedCensorToneFollowsLeadingFade(t *testing.T) {
	cmd := StitchCommandFPSStrict([]Segment{{Type: SegmentClip, Input: "a.mp4", Duration: time.Second, HasAudio: true, CensorControl: "control.flac"}}, []*Transition{{Type: "fade", In: 400 * time.Millisecond}}, "out.mp4", nil, nil, 160, 90, 12)
	joined := strings.Join(cmd.Build(), " ")
	if !strings.Contains(joined, "[ct0]pan=stereo|c0=c1|c1=c1,afade=t=in:st=0:d=0.400000[tone0]") {
		t.Fatalf("tone must fade with source: %s", joined)
	}
}

func TestSegmentSpeedRetimesSourceWithoutChangingOutputLength(t *testing.T) {
	fast := StitchCommandFPSStrict([]Segment{{
		Type: SegmentClip, Input: "a.mp4", Duration: time.Second, Speed: 4, HasAudio: true,
	}}, nil, "out.mp4", nil, nil, 160, 90, 24)
	fastGraph := strings.Join(fast.Build(), " ")
	for _, want := range []string{"-t 4.000", "setpts=(PTS-STARTPTS)/4.000000", "atempo=2.0,atempo=2.000000", "atrim=end=4.000000000", "trim=duration=1.000000"} {
		if !strings.Contains(fastGraph, want) {
			t.Errorf("speed 4 missing %s: %s", want, fastGraph)
		}
	}
	slow := StitchCommandFPSStrict([]Segment{{
		Type: SegmentClip, Input: "a.mp4", Duration: time.Second, Speed: 0.25, HasAudio: true,
	}}, nil, "out.mp4", nil, nil, 160, 90, 24)
	slowGraph := strings.Join(slow.Build(), " ")
	if !strings.Contains(slowGraph, "atempo=0.5,atempo=0.500000") || !strings.Contains(slowGraph, "-t 0.250") {
		t.Fatalf("speed 0.25 graph: %s", slowGraph)
	}
	normal := StitchCommandFPSStrict([]Segment{{
		Type: SegmentClip, Input: "a.mp4", Duration: time.Second, Speed: 1, HasAudio: true,
	}}, nil, "out.mp4", nil, nil, 160, 90, 24)
	normalGraph := strings.Join(normal.Build(), " ")
	if strings.Contains(normalGraph, "atempo=") || strings.Contains(normalGraph, "setpts=(PTS-STARTPTS)/") || strings.Contains(normalGraph, "-t 2.000") {
		t.Fatalf("unity speed changed the trim: %s", normalGraph)
	}
}

func TestStitchFadeBlackUsesNormalizedXfadeInputsAndAudioOverlap(t *testing.T) {
	cmd := StitchCommandFPSStrict([]Segment{
		{Type: SegmentClip, Input: "first.mp4", Duration: 2 * time.Second, HasAudio: true},
		{Type: SegmentClip, Input: "second.mp4", Duration: 2 * time.Second, HasAudio: true},
	}, []*Transition{nil, {Type: "fade_black", Duration: 500 * time.Millisecond}}, "out.mp4", nil, nil, 320, 180, 24)
	joined := strings.Join(cmd.Build(), " ")
	for _, want := range []string{"xfade=transition=fadeblack:duration=0.500000:offset=1.500000", "acrossfade=d=0.500000", "settb=expr=1/24", "format=yuv420p", "setsar=1"} {
		if !strings.Contains(joined, want) {
			t.Errorf("transition graph missing %q: %s", want, joined)
		}
	}
}

func TestUseFilterComplexReplacesAVFilters(t *testing.T) {
	cmd := NewCommand("in.mp4", "out.mp4", Filter("scale=2:2"), AudioFilter("loudnorm"))
	cmd.UseFilterComplex([]string{"bed.wav"}, "[0:a]anull[aout]", []string{"0:v", "[aout]"})
	args := strings.Join(cmd.Build(), " ")
	if strings.Contains(args, "-af ") || strings.Contains(args, "-vf ") {
		t.Fatalf("graph still has simple filters: %s", args)
	}
	if !strings.Contains(args, "-filter_complex") || !strings.Contains(args, "-i bed.wav") || !strings.Contains(args, "-map [aout]") {
		t.Fatalf("missing graph: %s", args)
	}
}

func TestMultiCropCensorBed(t *testing.T) {
	shots := crops.ShotList{
		{CropID: "a", Start: 1, End: 2},
		{CropID: "a", Start: 2, End: 3},
	}
	crop := crops.Crop{ID: "a", X: 0.5, Y: 0.5, Width: 0.5, Height: 0.5}
	cmd := MultiCropCommand("in.mp4", shots, map[string]crops.Crop{"a": crop}, 1920, 1080, "out.mp4",
		AudioFilter("volume=0:enable='between(t\\,0\\,1)'"),
		WithCensorBed("bed.wav", `between(t\,0.000\,1.000)`),
	)
	args := strings.Join(cmd.Build(), " ")
	if !strings.Contains(args, "-i bed.wav") || !strings.Contains(args, "amix=inputs=2:duration=first:normalize=0") {
		t.Fatalf("%s", args)
	}
}

func TestMulticamChainsTwoShotsHasSplitCropXfade(t *testing.T) {
	cropA := crops.Crop{ID: "camA", X: 0.25, Y: 0.5, Width: 0.4, Height: 0.8}
	cropB := crops.Crop{ID: "camB", X: 0.75, Y: 0.5, Width: 0.4, Height: 0.8}
	shots := crops.ShotList{
		{CropID: "camA", Start: 0, End: 1.0, TransitionOut: &crops.ShotTransition{Type: "fade_black", Duration: 0.2}},
		{CropID: "camB", Start: 1.0, End: 2.0},
	}
	cmd := StitchCommandFPS([]Segment{{
		Type:     SegmentClip,
		Input:    "input.mp4",
		Duration: 2 * time.Second,
		HasAudio: true,
		Crops:    crops.CropArray{cropA, cropB},
		Shots:    shots,
	}}, nil, "out.mp4", nil, nil, 1920, 1080, 30)
	args := strings.Join(cmd.Build(), " ")
	for _, part := range []string{"split=", "crop=", "xfade=transition=fadeblack", "settb=expr=1/30", "format=yuv420p"} {
		if !strings.Contains(args, part) {
			t.Fatalf("multicam filter_complex missing %q: %s", part, args)
		}
	}
	if !strings.Contains(args, "force_original_aspect_ratio=increase") {
		t.Fatalf("expected punch-in fill scale: %s", args)
	}
	if StitchCopyEligible([]Segment{{
		Type: SegmentClip, Input: "input.mp4", Duration: time.Second, HasAudio: true,
		Shots: shots, Crops: crops.CropArray{cropA, cropB},
	}}, nil) {
		t.Fatal("multicam should force re-encoding")
	}
}

func TestMultiCropFadeBlackUsesNormalizedXfadeInputs(t *testing.T) {
	shots := crops.ShotList{
		{CropID: "a", Start: 0, End: 1, TransitionOut: &crops.ShotTransition{Type: "fade_black", Duration: .2}},
		{CropID: "b", Start: 1, End: 2},
	}
	cropMap := map[string]crops.Crop{
		"a": {ID: "a", X: .5, Y: .5, Width: .5, Height: .5},
		"b": {ID: "b", X: .5, Y: .5, Width: .5, Height: .5},
	}
	joined := strings.Join(MultiCropCommand("in.mp4", shots, cropMap, 320, 180, "out.mp4").Build(), " ")
	for _, want := range []string{"xfade=transition=fadeblack", "settb=expr=1/30", "format=yuv420p", "setsar=1"} {
		if !strings.Contains(joined, want) {
			t.Errorf("multicrop graph missing %q: %s", want, joined)
		}
	}
}

func TestMulticamChainsMissingCropFallsBack(t *testing.T) {
	cmd := StitchCommandFPS([]Segment{{
		Type:     SegmentClip,
		Input:    "input.mp4",
		Duration: time.Second,
		HasAudio: true,
		Crops:    crops.CropArray{{ID: "other", X: 0.5, Y: 0.5, Width: 0.5, Height: 0.5}},
		Shots:    crops.ShotList{{CropID: "missing", Start: 0, End: 1}},
	}}, nil, "out.mp4", nil, nil, 1920, 1080, 30)
	args := strings.Join(cmd.Build(), " ")
	if strings.Contains(args, "split=") || strings.Contains(args, "xfade") {
		t.Fatalf("expected full-frame fallback, got multicam: %s", args)
	}
}

func TestMulticamWinsOverLayout(t *testing.T) {
	cmd := StitchCommandFPS([]Segment{{
		Type:     SegmentClip,
		Input:    "input.mp4",
		Duration: 2 * time.Second,
		HasAudio: true,
		Layout:   &Layout{Mode: "preserve_scene"},
		Crops:    crops.CropArray{{ID: "a", X: 0.3, Y: 0.5, Width: 0.4, Height: 0.7}, {ID: "b", X: 0.7, Y: 0.5, Width: 0.4, Height: 0.7}},
		Shots: crops.ShotList{
			{CropID: "a", Start: 0, End: 1},
			{CropID: "b", Start: 1, End: 2},
		},
	}}, nil, "out.mp4", nil, nil, 1080, 1920, 30)
	args := strings.Join(cmd.Build(), " ")
	if strings.Contains(args, "boxblur") || strings.Contains(args, "vstack") {
		t.Fatalf("layout should not apply when shots present: %s", args)
	}
	if !strings.Contains(args, "split=") || !strings.Contains(args, "xfade") {
		t.Fatalf("expected multicam chains: %s", args)
	}
}

func TestStitchHardCutDecoderThreadsAreBoundedPerInput(t *testing.T) {
	segments := []Segment{
		{Type: SegmentClip, Input: "one.mp4", Duration: time.Second, HasAudio: true},
		{Type: SegmentClip, Input: "two.mp4", Duration: time.Second, HasAudio: true},
		{Type: SegmentClip, Input: "three.mp4", Duration: time.Second, HasAudio: true},
	}
	inputThreadFlags := func(args []string) []string {
		var flags []string
		blockStart := 0
		for i, arg := range args {
			if arg != "-i" {
				continue
			}
			threads := ""
			for j := blockStart; j+1 < i; j++ {
				if args[j] == "-threads" {
					threads = args[j+1]
				}
			}
			flags = append(flags, threads)
			blockStart = i + 2
		}
		return flags
	}
	build := func(transitions []*Transition, exportThreads int) []string {
		return StitchCommandFPS(
			segments, transitions, "out.mp4", nil, nil, 320, 180, 30,
			VideoCodec("libx264"), ExportThreads(exportThreads),
		).Build()
	}

	for _, tc := range []struct {
		name          string
		transitions   []*Transition
		exportThreads int
		want          string
	}{
		{name: "hard cuts use at least two per input", exportThreads: 4, want: "2"},
		{name: "one-thread budget remains one", exportThreads: 1, want: "1"},
		{name: "transition uses shared budget", transitions: []*Transition{nil, {Type: "fade", Duration: 100 * time.Millisecond}}, exportThreads: 4, want: "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := inputThreadFlags(build(tc.transitions, tc.exportThreads))
			if len(flags) != len(segments) {
				t.Fatalf("got %d input thread flags, want %d: %v", len(flags), len(segments), flags)
			}
			for i, got := range flags {
				if got != tc.want {
					t.Errorf("input %d has -threads %q, want %q (all inputs %v)", i, got, tc.want, flags)
				}
			}
		})
	}
}
