package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchEditorTimelineRendersResolvedTracksWithoutScript(t *testing.T) {
	timeline := stitch.Timeline{
		DurationUS: 10_000_000,
		FPS:        30,
		Segments: []stitch.TimelineSegment{{
			ID: "segment-a", Type: "video", Text: "Opening", StartUS: 2_000_000, EndUS: 5_000_000, DurationUS: 3_000_000,
			AudioSplit: true, AudioStartUS: -500_000, AudioEndUS: 6_000_000,
		}},
		Captions: []stitch.TimelineCaption{{Caption: stitch.Caption{
			ID: "caption-a", Text: "hello <world>", StartUS: 3_000_000, EndUS: 4_000_000,
		}}},
		Overlays: []stitch.Overlay{{ID: "overlay-a", Text: "Title", StartUS: 1_000_000, EndUS: 6_000_000, Visible: true}},
		CensorIntervals: []stitch.TimelineCensorInterval{
			{ID: "bleep-a", SegmentID: "segment-a", Word: "damn", StartUS: 3_500_000, EndUS: 3_750_000},
			{ID: "mark-a", Word: "hello", StartUS: -200_000, EndUS: 800_000, Manual: true},
			{ID: "gone", Word: "nope", StartUS: -2_000_000, EndUS: -1_000, Manual: true},
		},
	}
	var out bytes.Buffer
	if err := StitchEditorTimeline(timeline).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`id="stitch-timeline"`, `data-duration-us="10000000"`, `--timeline-gutter:6rem`,
		`id="stitch-timeline-ruler"`, `data-ruler-tick`, `data-time-us="5000000"`,
		`id="stitch-timeline-tracks"`, `data-track="sequence"`, `id="stitch-timeline-segment-segment-a"`,
		`left:20.000000%;width:30.000000%`, `id="stitch-timeline-caption-caption-a"`,
		`&lt;world&gt;`, `id="stitch-timeline-overlay-overlay-a"`, `id="stitch-timeline-bleep-bleep-a"`,
		`id="stitch-timeline-playhead"`,
		`class="timeline-audio"`, `data-timeline-audio`, `left:0.000000%;width:60.000000%`,
		`data-censor-mark`, `data-mark-id="mark-a"`, `shift-click to remove`,
		`data-thumbnail-state="unavailable"`, `No video`, `No audio`, `Opening`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered timeline missing %q", want)
		}
	}
	lex := html[strings.Index(html, `id="stitch-timeline-bleep-bleep-a"`):]
	lex = lex[:strings.Index(lex, "</span>")]
	if strings.Contains(lex, "data-censor-mark") || !strings.Contains(lex, `left:35.000000%;width:2.500000%`) {
		t.Fatalf("lexicon bleep changed: %s", lex)
	}
	if strings.Contains(html, `id="stitch-timeline-bleep-gone"`) {
		t.Fatal("a bleep that ends before the project was rendered")
	}
	if strings.Contains(html, "<video") || strings.Contains(html, "<script") {
		t.Fatal("timeline component must not add media elements or scripts")
	}
}

func TestTimelineSegmentLabelUsesTextTitleOrSourceHint(t *testing.T) {
	short := stitch.TimelineSegment{Type: "clip", Text: "  Handoff short beat  "}
	if got := timelineSegmentLabel(short); got != "Handoff short beat" {
		t.Fatalf("text label = %q", got)
	}
	legacy := stitch.TimelineSegment{Type: "clip", Legacy: []byte(`{"title":"Handoff long beat","text":""}`)}
	if got := timelineSegmentLabel(legacy); got != "Handoff long beat" {
		t.Fatalf("legacy title = %q", got)
	}
	textWins := stitch.TimelineSegment{Type: "clip", Text: "Handoff short beat", Legacy: []byte(`{"title":"other"}`)}
	if got := timelineSegmentLabel(textWins); got != "Handoff short beat" {
		t.Fatalf("text should win over legacy, got %q", got)
	}
	hint := stitch.TimelineSegment{Type: "video", VideoID: "bf7afb79-9d10-5076-8f35-077fdbf771cf"}
	if got := timelineSegmentLabel(hint); got != "Video · bf7afb79" {
		t.Fatalf("source hint = %q", got)
	}
	if got := timelineSegmentLabel(stitch.TimelineSegment{Type: "gap"}); got != "Gap" {
		t.Fatalf("gap = %q", got)
	}
	if timelineThumbnailState("") != "unavailable" || timelineThumbnailState("video") != "loading" {
		t.Fatal("thumbnail state did not distinguish a missing video")
	}
	if timelineSegmentSpan(stitch.TimelineSegment{StartUS: 4_000_000, EndUS: 6_500_000}) != 2_500_000 {
		t.Fatal("span should follow the visible end when duration is unset")
	}
}

func TestTimelinePositionClampsToDuration(t *testing.T) {
	for _, tc := range []struct {
		value, duration int64
		want            float64
	}{{-1, 10, 0}, {5, 0, 0}, {5, 10, 50}, {12, 10, 100}} {
		if got := timelinePosition(tc.value, tc.duration); got != tc.want {
			t.Errorf("timelinePosition(%d, %d) = %v, want %v", tc.value, tc.duration, got, tc.want)
		}
	}
}
