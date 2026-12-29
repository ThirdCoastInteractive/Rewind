package stitch

import (
	"strings"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestProjectTimelineUsesCutCoordinatesForStoredTranscriptBleeps(t *testing.T) {
	start, end := 2.1, 2.3
	cues := map[string][]censor.RichCue{"video": {{Start: 2, End: 2.5, Text: "shit", Words: []censor.RichWord{{Text: "shit", Word: "shit", Start: &start, End: &end}}}}}
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "cut", Type: "clip", VideoID: "video", StartUS: 1_000_000, SourceInUS: 2_000_000, DurationUS: 1_000_000}}}
	opts := censor.Options{Enabled: true, Moderate: true, Mode: "silence", Mask: "asterisks", PadMS: 50}
	timeline, err := ProjectTimeline(d, &opts, cues)
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline.Segments) != 2 || timeline.Segments[1].SourceOutUS != 3_000_000 {
		t.Fatalf("resolved segments = %+v", timeline.Segments)
	}
	if len(timeline.CensorIntervals) != 1 {
		t.Fatalf("censor intervals = %+v", timeline.CensorIntervals)
	}
	got := timeline.CensorIntervals[0]
	if got.StartUS != 1_050_000 || got.EndUS != 1_350_000 || got.Untimed {
		t.Fatalf("interval = [%d,%d) untimed %v, want [1050000,1350000)", got.StartUS, got.EndUS, got.Untimed)
	}
	if len(timeline.FallbackWords) != 0 {
		t.Fatalf("timed word listed as untimed: %#v", timeline.FallbackWords)
	}
}

func TestProjectTimelineKeepsCaptionAndCensorTimesOnCanonicalFadeOverlapClock(t *testing.T) {
	d := Document{
		Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080,
		Segments: []Segment{
			{ID: "a", Type: "clip", VideoID: "va", StartUS: 0, DurationUS: 2_000_000},
			{ID: "b", Type: "clip", VideoID: "vb", StartUS: 1_500_000, DurationUS: 2_000_000, Transition: &Transition{Kind: "fade", DurationUS: 500_000}},
			{ID: "c", Type: "clip", VideoID: "vc", StartUS: 3_000_000, DurationUS: 2_000_000, Transition: &Transition{Kind: "fade_black", DurationUS: 500_000}},
		},
		Captions: []Caption{
			{ID: "cap-b", SegmentID: "b", Text: "B cue", StartUS: 2_100_000, EndUS: 2_500_000},
			{ID: "cap-c", SegmentID: "c", Text: "C cue", StartUS: 3_300_000, EndUS: 3_700_000},
		},
	}
	startB, endB := 0.6, 0.8
	startC, endC := 0.3, 0.5
	startA, endA := 0.2, 0.4
	cues := map[string][]censor.RichCue{
		"va": {{Start: .2, End: .4, Text: "hello", Words: []censor.RichWord{{Text: "hello", Word: "hello", Start: &startA, End: &endA}}}},
		"vb": {{Start: .5, End: .9, Text: "shit", Words: []censor.RichWord{{Text: "shit", Word: "shit", Start: &startB, End: &endB}}}},
		"vc": {{Start: .2, End: .6, Text: "shit", Words: []censor.RichWord{{Text: "shit", Word: "shit", Start: &startC, End: &endC}}}},
	}
	options := censor.Options{Enabled: true, Moderate: true, Mode: "silence", PadMS: 50}
	timeline, err := ProjectTimeline(d, &options, cues)
	if err != nil {
		t.Fatal(err)
	}
	gotCaptions := map[string]Caption{}
	for _, caption := range timeline.Captions {
		gotCaptions[caption.ID] = caption.Caption
	}
	if gotCaptions["cap-b"].StartUS != 2_100_000 || gotCaptions["cap-c"].StartUS != 3_300_000 {
		t.Fatalf("canonical caption times shifted: %+v", gotCaptions)
	}
	gotBleeps := map[string]TimelineCensorInterval{}
	for _, interval := range timeline.CensorIntervals {
		gotBleeps[interval.SegmentID] = interval
	}
	if gotBleeps["b"].StartUS != 2_050_000 || gotBleeps["b"].EndUS != 2_350_000 || gotBleeps["c"].StartUS != 3_250_000 || gotBleeps["c"].EndUS != 3_550_000 {
		t.Fatalf("canonical bleep times shifted: %+v", gotBleeps)
	}
}

func TestProjectTimelineCarriesSourceGeometryIntoPane(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "cut", Type: "clip", VideoID: "video", DurationUS: 1_000_000}}}
	timeline, err := ProjectTimelineWithSources(d, nil, TimelineSources{Dimensions: map[string]SourceDimensions{"video": {Width: 1080, Height: 1920}}})
	if err != nil {
		t.Fatal(err)
	}
	pane := timeline.Segments[0].LayoutSpans[0].Panes[0]
	if pane.SourceWidth != 1080 || pane.SourceHeight != 1920 || pane.Fit != "cover" {
		t.Fatalf("pane source geometry = %+v", pane)
	}
}

func TestProjectTimelineMasksCaptionTextWithExportCensorOptions(t *testing.T) {
	d := Document{
		Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080,
		Segments: []Segment{{ID: "cut", Type: "clip", VideoID: "video", DurationUS: 1_000_000}},
		Captions: []Caption{{ID: "caption", SegmentID: "cut", Text: "shit now", StartUS: 0, EndUS: 1_000_000, Words: []Word{{Text: "shit", StartUS: 0, EndUS: 250_000}, {Text: "now", StartUS: 250_000, EndUS: 500_000}}}},
	}
	opts := censor.Options{Enabled: true, Moderate: true, Mode: "silence", Mask: "asterisks"}
	start, end := 0.1, 0.2
	cues := map[string][]censor.RichCue{"video": {{Start: 0, End: 1, Text: "shit now", Words: []censor.RichWord{{Text: "shit", Word: "shit", Start: &start, End: &end}}}}}
	timeline, err := ProjectTimeline(d, &opts, cues)
	if err != nil {
		t.Fatal(err)
	}
	got := timeline.PreviewCaptions[0]
	if got.Text != "**** now" || got.Words[0].Text != "****" || got.Words[1].Text != "now" {
		t.Fatalf("censored caption = %+v", got)
	}
	opts.Enabled = false
	timeline, err = ProjectTimeline(d, &opts, cues)
	if err != nil {
		t.Fatal(err)
	}
	if timeline.PreviewCaptions[0].Text != "shit now" {
		t.Fatalf("disabled censor changed caption text: %+v", timeline.PreviewCaptions[0])
	}
}

func TestProjectTimelineRequiresStoredCuesWhenCensorEnabled(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "cut", Type: "clip", VideoID: "video", DurationUS: 1_000_000}}}
	opts := censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks"}
	_, err := ProjectTimelineWithSources(d, &opts, TimelineSources{Titles: map[string]string{"video": "Sample source"}})
	if err == nil || err.Error() != `censor: video video "Sample source" has no word timings; re-transcribe it` {
		t.Fatalf("error = %v", err)
	}
}

func TestProjectTimelinePreviewPlaysAndRecordsAnUntimedSwear(t *testing.T) {
	shitStart, shitEnd := 0.10, 0.20
	nowStart, nowEnd := 0.40, 0.50
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "cut", Type: "clip", VideoID: "video", DurationUS: 1_000_000}}}
	opts := censor.Options{Enabled: true, Moderate: true, Mode: "silence", Mask: "asterisks"}
	cues := map[string][]censor.RichCue{"video": {{
		Start: 0, End: 1, Text: "shit now shit's",
		Words: []censor.RichWord{
			{Text: "shit", Start: &shitStart, End: &shitEnd},
			{Text: "now", Start: &nowStart, End: &nowEnd},
			{Text: "shit's"},
		},
	}}}
	timeline, err := ProjectTimelineWithSources(d, &opts, TimelineSources{Cues: cues, LenientWordTiming: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline.CensorIntervals) != 1 {
		t.Fatalf("expected only the timed word: %+v", timeline.CensorIntervals)
	}
	timed := timeline.CensorIntervals[0]
	if timed.Word != "shit" || timed.StartUS != 100_000 || timed.EndUS != 200_000 {
		t.Fatalf("timed bleep = %+v", timed)
	}
	if len(timeline.WordTimingVideoIDs) != 1 || timeline.WordTimingVideoIDs[0] != "video" || timeline.WordTimingNote != WordTimingPreviewNote {
		t.Fatalf("word timing queue = %+v note=%q", timeline.WordTimingVideoIDs, timeline.WordTimingNote)
	}
}

func TestProjectTimelinePreviewContinuesWhenSourceCuesAreMissing(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "cut", Type: "clip", VideoID: "video", DurationUS: 1_000_000}}}
	opts := censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks"}
	timeline, err := ProjectTimelineWithSources(d, &opts, TimelineSources{Titles: map[string]string{"video": "Sample source"}, LenientWordTiming: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline.Segments) == 0 || len(timeline.WordTimingVideoIDs) != 1 || timeline.WordTimingNote == "" {
		t.Fatalf("timeline = %+v", timeline)
	}
}

func TestProjectTimelineReportsUntimedFlaggedWordsWithoutExtendingTheirAudio(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "cut", Type: "clip", VideoID: "video", StartUS: 0, SourceInUS: 0, DurationUS: 40_000_000}}}
	opts := censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks", PadMS: 50, Extra: "dance"}
	cues := map[string][]censor.RichCue{"video": {{Start: 30.57, End: 35.57, Text: "You wanna dance"}}}
	for _, lenient := range []bool{false, true} {
		timeline, err := ProjectTimelineWithSources(d, &opts, TimelineSources{Cues: cues, LenientWordTiming: lenient})
		if err != nil {
			t.Fatalf("lenient %v: %v", lenient, err)
		}
		if len(timeline.CensorIntervals) != 0 {
			t.Fatalf("untimed cue produced an audio interval: %+v", timeline.CensorIntervals)
		}
		if len(timeline.WordTimingVideoIDs) != 1 || timeline.WordTimingNote == "" {
			t.Fatalf("lenient %v queue %+v", lenient, timeline.WordTimingVideoIDs)
		}
	}
	untimedWords := map[string][]censor.RichCue{"video": {{
		Start: 30.57, End: 35.57, Text: "You wanna dance",
		Words: []censor.RichWord{{Text: "You"}, {Text: "wanna"}, {Text: "dance"}},
	}}}
	timeline, err := ProjectTimeline(d, &opts, untimedWords)
	if err != nil || len(timeline.CensorIntervals) != 0 || len(timeline.WordTimingVideoIDs) != 1 {
		t.Fatalf("untimed words %+v %v", timeline, err)
	}
}

func TestProjectTimelineStillRefusesUntimedTranscriptWithNoFlaggedWord(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "cut", Type: "clip", VideoID: "video", DurationUS: 1_000_000}}}
	opts := censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks"}
	cues := map[string][]censor.RichCue{"video": {{Start: 0, End: 1, Text: "hello there"}}}
	if _, err := ProjectTimeline(d, &opts, cues); err == nil || !strings.Contains(err.Error(), `video video "" has no word timings`) {
		t.Fatalf("error = %v", err)
	}
}

func TestDisabledCensorDoesNotFallbackBleep(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "cut", Type: "clip", VideoID: "video", DurationUS: 40_000_000}}}
	opts := censor.Options{Enabled: false, Mode: "silence", Extra: "dance"}
	cues := map[string][]censor.RichCue{"video": {{Start: 30.57, End: 35.57, Text: "You wanna dance"}}}
	timeline, err := ProjectTimeline(d, &opts, cues)
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline.CensorIntervals) != 0 || len(timeline.FallbackWords) != 0 || len(timeline.WordTimingVideoIDs) != 0 {
		t.Fatalf("disabled censor beeped %+v fallback %#v", timeline.CensorIntervals, timeline.FallbackWords)
	}
}

func TestProjectTimelineSkipsWordTimingsWhenSourceAudioIsSilent(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "card", Type: "clip", VideoID: "video", DurationUS: 1_000_000}}}
	opts := censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", ToneHz: 1000}
	timeline, err := ProjectTimelineWithSources(d, &opts, TimelineSources{
		Titles:     map[string]string{"video": "endscreen_horizontal"},
		Speechless: map[string]bool{"video": true},
		Cues:       map[string][]censor.RichCue{"video": {{Start: 1, End: 3, Text: "You"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(timeline.CensorIntervals) != 0 {
		t.Fatalf("intervals = %+v", timeline.CensorIntervals)
	}
}

func TestProjectTimelineNamesTitleWhenSourceCuesAreMissing(t *testing.T) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "cut", Type: "clip", VideoID: "video", DurationUS: 1_000_000}}}
	opts := censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks"}
	_, err := ProjectTimelineWithSources(d, &opts, TimelineSources{Titles: map[string]string{"video": "Sample source"}})
	if err == nil || err.Error() != `censor: video video "Sample source" has no word timings; re-transcribe it` {
		t.Fatalf("error = %v", err)
	}
}

func TestResolveProjectCensorSettingsPrecedence(t *testing.T) {
	project := &censor.Options{Enabled: true, Mode: "tone", Mask: "asterisks", ToneHz: 900}
	explicit := &censor.Options{Enabled: false}
	runtimeDefault := &censor.Options{Enabled: true, Mode: "silence", Mask: "asterisks"}
	got, err := ResolveProjectCensorSettings(project, explicit, runtimeDefault)
	if err != nil || got == nil || got.Enabled {
		t.Fatalf("explicit override got=%+v err=%v", got, err)
	}
	got, err = ResolveProjectCensorSettings(project, nil, runtimeDefault)
	if err != nil || got == nil || got.Mode != "tone" {
		t.Fatalf("project setting got=%+v err=%v", got, err)
	}
	got, err = ResolveProjectCensorSettings(nil, nil, runtimeDefault)
	if err != nil || got == nil || got.Mode != "silence" {
		t.Fatalf("runtime default got=%+v err=%v", got, err)
	}
}

func BenchmarkTimelineRepeatedVideo(b *testing.B) {
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1920, Height: 1080}
	for i := range 20 {
		d.Segments = append(d.Segments, Segment{ID: string(rune('a' + i)), Type: "clip", VideoID: "video", StartUS: int64(i) * 1000000, SourceInUS: int64(i) * 1000000, DurationUS: 1000000})
	}
	source := map[string][]censor.RichCue{}
	for i := range 1000 {
		start, end := float64(i)+.1, float64(i)+.3
		source["video"] = append(source["video"], censor.RichCue{Start: float64(i), End: float64(i + 1), Text: "dance now", Words: []censor.RichWord{{Text: "dance", Start: &start, End: &end}}})
	}
	opts := censor.Options{Enabled: true, Mode: "silence", Extra: "dance"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		timeline, err := ProjectTimeline(d, &opts, source)
		if err != nil || len(timeline.CensorIntervals) != 20 {
			b.Fatalf("got %d censor intervals, err %v", len(timeline.CensorIntervals), err)
		}
	}
}
