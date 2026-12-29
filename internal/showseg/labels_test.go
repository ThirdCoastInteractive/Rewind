package showseg

import (
	"testing"

	"thirdcoast.systems/rewind/pkg/captions"
)

func TestLabelRangesSponsorMusicAndCredits(t *testing.T) {
	cues := []captions.Cue{
		{Start: 0, End: 8, Text: "This video is sponsored by PrizePicks. Use code Lucy."},
		{Start: 30, End: 40, Text: "the host starts the story"},
		{Start: 40, End: 48, Text: "line one\nline two"},
		{Start: 90, End: 100, Text: "thanks for watching and follow me"},
	}
	sounds := []SoundSpan{{Kind: "music", Start: 20, End: 50}}
	labels := LabelRanges(cues, sounds)
	if len(labels) != 4 {
		t.Fatalf("%+v", labels)
	}
	if labels[0].Kind != "ad_read" || labels[1].Kind != "music" || labels[2].Kind != "lyrics" || labels[3].Kind != "credits" {
		t.Fatalf("%+v", labels)
	}
}

func TestApplyLabelsExtendsOpeningMusicAndSkipsAd(t *testing.T) {
	cues := []captions.Cue{
		{Start: 0, End: 12, Text: "use code Lucy at PrizePicks"},
		{Start: 30, End: 90, Text: "the host starts the show"},
	}
	got := ApplyLabels(Detect(cues), cues, []SoundSpan{{Kind: "music", Start: 0, End: 30}})
	if !got.IntroExcluded || got.IntroStart != 0 || got.IntroEnd != 30 {
		t.Fatalf("intro %+v", got)
	}
	if len(got.Segments) != 1 || got.Segments[0].Start != 30 || got.Segments[0].Kind == "ad_read" {
		t.Fatalf("segments %+v", got.Segments)
	}
}

func TestTrimAdReadKeepsLongestFreePiece(t *testing.T) {
	labels := []RangeLabel{{Start: 0, End: 20, Kind: "ad_read"}, {Start: 40, End: 50, Kind: "ad_read"}}
	start, end, ok := TrimAdRead(10, 45, labels)
	if !ok || start != 20 || end != 40 {
		t.Fatalf("trimmed %v-%v ok=%v", start, end, ok)
	}
	if _, _, ok = TrimAdRead(0, 20, labels); ok {
		t.Fatal("full ad read was kept")
	}
	if _, _, ok = TrimAdRead(0, 20.1, labels); ok {
		t.Fatal("sliver under 0.2s was kept")
	}
	start, end, ok = TrimAdRead(0, 5, nil)
	if !ok || start != 0 || end != 5 {
		t.Fatalf("missing labels %v-%v ok=%v", start, end, ok)
	}
}

func TestSpanKindMarksSponsorTextAndCoverage(t *testing.T) {
	if SpanKind("PrizePicks read", "", 0, 30, nil) != "ad_read" {
		t.Fatal("title")
	}
	if SpanKind("chapter", "use code at the break", 0, 30, nil) != "ad_read" {
		t.Fatal("summary")
	}
	labels := []RangeLabel{{Start: 0, End: 8, Kind: "ad_read"}}
	if SpanKind("chapter", "the host talks", 0, 10, labels) != "ad_read" {
		t.Fatal("80 percent")
	}
	labels[0].End = 7.9
	if SpanKind("chapter", "the host talks", 0, 10, labels) != "talk" {
		t.Fatal("under 80 percent")
	}
}

func TestApplyLabelsCapsOpeningMusic(t *testing.T) {
	cues := []captions.Cue{{Start: 20 * 60, End: 21 * 60, Text: "after a long theme"}}
	got := ApplyLabels(Detect(cues), cues, []SoundSpan{{Kind: "music", Start: 0, End: 20 * 60}})
	if got.IntroEnd != openingMusicCapSeconds {
		t.Fatalf("intro end %v", got.IntroEnd)
	}
	if len(got.Segments) != 1 || got.Segments[0].Start != 20*60 {
		t.Fatalf("segments %+v", got.Segments)
	}
}
