package stitch

import "testing"

func TestAlignmentRangesUsesSourceWindowsWithoutCaptions(t *testing.T) {
	video := "825c304a-a5b9-58e8-84a0-85475f9a8fba"
	other := "d05e28cd-bb01-5a59-8c5b-d0c015f0018f"
	doc := Document{FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{
		{ID: "a", Type: "video", VideoID: video, SourceInUS: 10_000_000, DurationUS: 2_000_000, Speed: 2},
		{ID: "b", Type: "video", VideoID: video, SourceInUS: 12_500_000, DurationUS: 1_000_000},
		{ID: "c", Type: "video", VideoID: other, SourceInUS: 0, DurationUS: 4_000_000},
		{ID: "gap", Type: "gap", VideoID: video, DurationUS: 1_000_000},
	}}
	if len(doc.Captions) != 0 {
		t.Fatal("captionless fixture grew captions")
	}
	ranges := AlignmentRanges(doc)
	got := ranges[video]
	if len(got) != 1 || got[0][0] != 10 || got[0][1] != 14 {
		t.Fatalf("video ranges %#v", got)
	}
	otherRanges := ranges[other]
	if len(otherRanges) != 1 || otherRanges[0][0] != 0 || otherRanges[0][1] != 4 {
		t.Fatalf("other %#v", otherRanges)
	}
}

func TestSameCueTextRejectsAChangedCue(t *testing.T) {
	before := []byte(`[{"text":"he fucking left"},{"text":"ok"}]`)
	if err := sameCueText(before, before); err != nil {
		t.Fatal(err)
	}
	after := []byte(`[{"text":"I'm sorry."},{"text":"ok"}]`)
	if err := sameCueText(before, after); err == nil {
		t.Fatal("alignment was allowed to replace cue text")
	}
}
