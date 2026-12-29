package showseg

import (
	"testing"

	"thirdcoast.systems/rewind/pkg/captions"
)

func TestDetectColdOpenBeforeIntroGap(t *testing.T) {
	cues := []captions.Cue{
		{Start: 0, End: 40, Text: "the host opens with a story about the city council vote"},
		{Start: 70, End: 200, Text: "the panel picks the story back up after the song"},
	}
	got := Detect(cues)
	if !got.IntroExcluded || got.IntroStart != 40 || got.IntroEnd != 70 {
		t.Fatalf("intro = %+v", got)
	}
	if len(got.Segments) != 2 {
		t.Fatalf("segments = %+v", got.Segments)
	}
	cold := got.Segments[0]
	if cold.Index != 1 || cold.Kind != "cold_open" || cold.Start != 0 || cold.End != 40 || cold.Reason != "speech before the intro package" {
		t.Fatalf("cold open = %+v", cold)
	}
	chapter := got.Segments[1]
	if chapter.Index != 2 || chapter.Kind != "chapter" || chapter.Start != 70 || chapter.End != 200 {
		t.Fatalf("chapter = %+v", chapter)
	}
	if cold.End > got.IntroStart || chapter.Start < got.IntroEnd || chapter.Start < cold.End {
		t.Fatalf("bounds include the intro or overlap: %+v", got)
	}
}

func TestDetectMusicIntroHasNoColdOpen(t *testing.T) {
	cues := []captions.Cue{
		{Start: 0, End: 15, Text: "[Music]"},
		{Start: 15, End: 30, Text: "♪"},
		{Start: 30, End: 90, Text: "the host starts the show with the day's stories"},
	}
	got := Detect(cues)
	if !got.IntroExcluded || got.IntroStart != 0 || got.IntroEnd != 30 {
		t.Fatalf("intro = %+v", got)
	}
	if len(got.Segments) != 1 {
		t.Fatalf("segments = %+v", got.Segments)
	}
	seg := got.Segments[0]
	if seg.Index != 1 || seg.Kind != "chapter" || seg.Start != 30 || seg.End != 90 || seg.Reason != "after the intro package" {
		t.Fatalf("segment = %+v", seg)
	}
	for _, s := range got.Segments {
		if s.Kind == "cold_open" || s.Start < got.IntroEnd {
			t.Fatalf("cold open or intro included: %+v", got)
		}
	}
}

func TestDetectSilenceSplitAtTenMinutes(t *testing.T) {
	cues := []captions.Cue{
		{Start: 0, End: 10 * 60, Text: "the show runs continuously through the opening"},
		{Start: 10*60 + 8, End: 90 * 60, Text: "the show resumes after the pause and runs to the close"},
	}
	got := Detect(cues)
	if got.IntroExcluded || got.IntroStart != 0 || got.IntroEnd != 0 {
		t.Fatalf("unexpected intro = %+v", got)
	}
	if len(got.Segments) != 2 {
		t.Fatalf("segments = %+v", got.Segments)
	}
	if got.Segments[0].Kind != "chapter" || got.Segments[1].Kind != "chapter" {
		t.Fatalf("kinds = %+v", got.Segments)
	}
	if got.Segments[0].Start != cues[0].Start || got.Segments[0].End != cues[0].End {
		t.Fatalf("first bounds = %+v", got.Segments[0])
	}
	if got.Segments[1].Start != cues[1].Start || got.Segments[1].End != cues[1].End {
		t.Fatalf("second bounds = %+v", got.Segments[1])
	}
	if got.Segments[1].Start-got.Segments[0].End != 8 || got.Segments[1].Reason != "silence" {
		t.Fatalf("silence split = %+v", got.Segments)
	}
	if got.Segments[1].Start < got.Segments[0].End {
		t.Fatalf("overlap = %+v", got.Segments)
	}
}

func TestDetectHandoffDoesNotSplitAShortChapter(t *testing.T) {
	cues := []captions.Cue{
		{Start: 0, End: 120, Text: "the host opens the hour with headlines and a long conversation about the bill"},
		{Start: 120, End: 130, Text: "welcome back to the second half of the program"},
		{Start: 130, End: 140, Text: "hey everybody we are staying with this story"},
		{Start: 140, End: 220, Text: "the guest keeps explaining the vote and what happens next"},
	}
	got := Detect(cues)
	if got.IntroExcluded {
		t.Fatalf("unexpected intro = %+v", got)
	}
	if len(got.Segments) != 2 {
		t.Fatalf("segments = %+v", got.Segments)
	}
	if got.Segments[0].Kind != "chapter" || got.Segments[0].Start != 0 || got.Segments[0].End != 120 || got.Segments[0].Reason != "continuous" {
		t.Fatalf("first = %+v", got.Segments[0])
	}
	if got.Segments[1].Kind != "chapter" || got.Segments[1].Start != 120 || got.Segments[1].End != 220 || got.Segments[1].Reason != "handoff" {
		t.Fatalf("second = %+v", got.Segments[1])
	}
	for _, s := range got.Segments {
		if s.Start == 130 {
			t.Fatalf("handoff 10s into the chapter split: %+v", got.Segments)
		}
	}
}

func TestMusicMarkerIsBracketedMusicOnly(t *testing.T) {
	for _, text := range []string{"", "♪", "[Music]", "[Intro]", "[theme song]", "[applause music]"} {
		if !isMusicMarker(text) {
			t.Errorf("expected music marker %q", text)
		}
	}
	for _, text := range []string{"[laughter]", "[applause]", "introduction to the guest", "the intro theme plays", "welcome back"} {
		if isMusicMarker(text) {
			t.Errorf("expected speech %q", text)
		}
	}
}

func TestDetectEmpty(t *testing.T) {
	for _, cues := range [][]captions.Cue{nil, {}} {
		got := Detect(cues)
		if got.IntroExcluded || got.IntroStart != 0 || got.IntroEnd != 0 || len(got.Segments) != 0 {
			t.Fatalf("empty result = %+v", got)
		}
	}
}
