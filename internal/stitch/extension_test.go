package stitch

import "testing"

func TestPlanExtensionRepeatedSourceAndTransition(t *testing.T) {
	d := baseDoc()
	d.Segments[0].VideoID = "source"
	d.Segments[0].SourceInUS = 4e6
	d.Segments[0].Speed = 2
	d.Segments[1].VideoID = "source"
	d.Segments[1].SourceInUS = 4e6
	d.Segments[1].StartUS = 9500000
	d.Segments[1].Transition = &Transition{Kind: "fade", DurationUS: 500000}
	d.Segments = append(d.Segments, Segment{Type: "title", Text: "End", ID: "end", StartUS: 14500000, DurationUS: 2e6})
	d.Captions[0].Words = []Word{{Text: "caption", StartUS: 1e6, EndUS: 2e6}}
	d.CensorMarks = []CensorMark{{ID: "silence", StartUS: 11e6, EndUS: 12e6}}
	s := Snapshot{Revision: 7, Document: d, Chapters: []YouTubeChapter{{Title: "Opening"}, {Title: "Cut", StartSeconds: 10}}}
	ranges := []ExtensionRange{{SegmentID: "a", VideoID: "source", In: 2e6, Out: 28e6}}
	plan, e := PlanExtension(s, ranges)
	if e != nil {
		t.Fatal(e)
	}
	got := plan.Proposed
	if plan.After-plan.Before != 3e6 || got.Captions[0].Words[0].StartUS != 2e6 || got.CensorMarks[0].StartUS != 14e6 || got.Overlays[0].StartUS != 1e6 || got.Segments[2].StartUS != 17500000 {
		t.Fatalf("incorrect remap %+v", plan)
	}
	if got.Segments[1].Transition.DurationUS != 500000 || got.Segments[1].SourceInUS != 4e6 || got.Segments[1].StartUS != 12500000 || plan.Chapters[1].StartSeconds != 13 {
		t.Fatal(plan)
	}
	if s.Document.Captions[0].Words[0].StartUS != 1e6 || s.Chapters[1].StartSeconds != 10 {
		t.Fatal("mutated preview input")
	}
	repeat, e := PlanExtension(s, ranges)
	if e != nil || plan.Hash != repeat.Hash {
		t.Fatalf("unstable plan %v", e)
	}
	s.Revision++
	stale, e := PlanExtension(s, ranges)
	if e != nil || plan.Hash == stale.Hash {
		t.Fatalf("stale preview hash %v", e)
	}
	if _, e = PlanExtension(s, append(ranges, ranges[0])); e == nil {
		t.Fatal("accepted duplicate occurrence")
	}
	ranges[0].Out = 22e6
	if _, e = PlanExtension(s, ranges); e == nil {
		t.Fatal("accepted a trim")
	}
}
func TestReviewTimelineDefect(t *testing.T) {
	d := baseDoc()
	d.Captions[0].EndUS = 99e6
	v := ReviewReport{Ready: true, Revision: 3}
	v.verifyTimeline(d)
	if v.Ready || len(v.Checks) == 0 || v.Checks[len(v.Checks)-1].Revision != 3 {
		t.Fatal(v)
	}
}
