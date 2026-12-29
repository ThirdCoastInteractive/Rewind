package stitch

import "testing"

func TestSourceRangesIgnoreTitleOnlyEdits(t *testing.T) {
	before := Document{Segments: []Segment{{Type: "video", VideoID: "v", SourceInUS: 1, DurationUS: 2}, {Type: "title", DurationUS: 4}}}
	after := before
	after.Title = "renamed"
	if sourceRangesChanged(before, after) {
		t.Fatal("title change looked like a new cut")
	}
	after.Segments = append([]Segment{}, before.Segments...)
	after.Segments[0].DurationUS = 9
	if !sourceRangesChanged(before, after) {
		t.Fatal("a longer cut was treated as the same ranges")
	}
}

func TestSameWorkAction(t *testing.T) {
	same := &SameWorkError{State: "existing_work"}
	if same.AllowedAction() != "open_project" {
		t.Fatalf("action %s", same.AllowedAction())
	}
	alt := &SameWorkError{State: "overlap_needs_override"}
	if alt.AllowedAction() != "stop" {
		t.Fatalf("action %s", alt.AllowedAction())
	}
}
