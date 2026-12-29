package main

import (
	"testing"

	"thirdcoast.systems/rewind/pkg/captions"
)

func TestRepairRejectsTailBeyondInput(t *testing.T) {
	c := offsetRepairCue(captions.Cue{Start: 2, End: 7, Words: []captions.Word{
		{Text: "there", Start: 2.1, End: 2.55},
		{Text: "extra", Start: 5.41, End: 5.8},
	}}, 100, 104)
	if c.End != 104 || checkRepairWordBounds([]captions.Cue{c}, 100, 104) == nil {
		t.Fatal("clipped caption must not publish out-of-window words")
	}
	c.Words[1].Start, c.Words[1].End = 103.91, 104.1
	if err := checkRepairWordBounds([]captions.Cue{c}, 100, 104); err != nil {
		t.Fatal(err)
	}
}

func TestRepairSliceEndOnServerEOF(t *testing.T) {
	cues := []captions.Cue{{Start: 100, End: 111}, {Start: 111, End: 115}, {Start: 114, End: 116}, {Start: 116, End: 128}}
	if got := repairSliceEnd(cues, 100, 128, false); got != 128 {
		t.Fatal(got)
	}
	if got := repairSliceEnd(cues, 100, 128, true); got != 116 {
		t.Fatal(got)
	}
	if got := repairSliceEnd(cues, 116, 128, true); got != 128 {
		t.Fatal(got)
	}
	if got := repairSliceEnd(nil, 100, 485, true); got != 400 {
		t.Fatal(got)
	}
	if got := repairSliceEnd(cues, 110, 118, true); got != 118 {
		t.Fatal(got)
	}
}
