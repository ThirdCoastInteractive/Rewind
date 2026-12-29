package transcription

import (
	"testing"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestReplaceRangePreservesOutsideAndClipsCrossingCue(t *testing.T) {
	old := []captions.Cue{
		{Start: 0, End: 10, Text: "before"},
		{Start: 10, End: 40, Text: "left edge overlap middle bridge right", Words: []captions.Word{
			{Text: "left", Start: 12, End: 14},
			{Text: "edge", Start: 18, End: 22},
			{Text: "middle", Start: 22, End: 28},
			{Text: "bridge", Start: 28, End: 32},
			{Text: "right", Start: 34, End: 38},
		}},
		{Start: 40, End: 50, Text: "after"},
	}
	got := ReplaceRange(old, []captions.Cue{{Start: 20, End: 30, Text: "repaired"}}, 20, 30)
	if len(got) != 5 || got[1].Start != 10 || got[1].End != 20 || got[1].Text != "left" || got[2].Text != "repaired" || got[3].Start != 30 || got[3].End != 40 || got[3].Text != "right" || got[4].Text != "after" {
		t.Fatalf("incorrect splice: %+v", got)
	}
	if len(got[1].Words) != 1 || got[1].Words[0].Text != "left" || got[1].Words[0].Start != 12 || got[1].Words[0].End != 14 {
		t.Fatalf("left fragment words: %+v", got[1].Words)
	}
	if len(got[3].Words) != 1 || got[3].Words[0].Text != "right" || got[3].Words[0].Start != 34 || got[3].Words[0].End != 38 {
		t.Fatalf("right fragment words: %+v", got[3].Words)
	}
	if old[1].End != 40 || old[1].Text != "left edge overlap middle bridge right" || len(old[1].Words) != 5 || old[1].Words[1].Start != 18 || old[1].Words[3].End != 32 {
		t.Fatalf("modified original cue: %+v", old[1])
	}
}

func TestReplaceRangeKeepsBoundaryTextWithoutWordTimings(t *testing.T) {
	old := []captions.Cue{{Start: 10, End: 40, Text: "legacy phrase"}}
	got := ReplaceRange(old, nil, 20, 30)
	if len(got) != 2 || got[0].Text != "legacy phrase" || got[1].Text != "legacy phrase" {
		t.Fatalf("wordless boundary text changed: %+v", got)
	}
}
