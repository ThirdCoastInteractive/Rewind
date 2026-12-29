package stitch

import (
	"context"
	"testing"
	"thirdcoast.systems/rewind/internal/alignment"
)

type passageAligner struct {
	calls   int
	request alignment.Request
}

func (a *passageAligner) Align(_ context.Context, r alignment.Request) (alignment.Result, error) {
	a.calls++
	a.request = r
	return alignment.Result{Words: []alignment.Word{{Text: "Hello", StartUS: 100_200_000, EndUS: 100_400_000}, {Text: "there", StartUS: 100_500_000, EndUS: 102_200_000}, {Text: "world", StartUS: 102_300_000, EndUS: 102_800_000}}}, nil
}
func TestCaptionPassageAlignsOnceAndRepartitionsEstimatedChunks(t *testing.T) {
	d := Document{Segments: []Segment{{ID: "s", Type: "video", VideoID: "v", StartUS: 5_000_000, SourceInUS: 100_000_000, DurationUS: 3_000_000}}, Captions: []Caption{
		{ID: "a", SegmentID: "s", Text: "Hello—there,", Language: "en", StartUS: 5_000_000, EndUS: 7_000_000, SourceVideoID: "v", SourceStartUS: 100_080_000, SourceEndUS: 102_000_000},
		{ID: "b", SegmentID: "s", Text: "world!", Language: "en", StartUS: 7_000_000, EndUS: 8_000_000, SourceVideoID: "v", SourceStartUS: 102_000_000, SourceEndUS: 103_000_000}}}
	claim := AlignmentClaim{AlignmentJob: AlignmentJob{CaptionID: "a", Language: "en"}, SourceVideoID: "v"}
	g, text, err := prepareCaptionAlignmentGroup(d, claim)
	if err != nil {
		t.Fatal(err)
	}
	a := &passageAligner{}
	result, err := runCaptionAlignmentGroup(context.Background(), a, "/media", claim, g, text)
	if err != nil {
		t.Fatal(err)
	}
	if a.calls != 1 || a.request.Text != "Hello—there, world!" || a.request.StartUS != 100_000_000 || a.request.EndUS != 103_000_000 {
		t.Fatalf("not full passage: %+v", a)
	}
	caps, err := partitionCaptionAlignmentGroup(*result.Group)
	if err != nil {
		t.Fatal(err)
	}
	if caps[0].EndUS != 7_200_000 || caps[1].StartUS != 7_300_000 || caps[0].ID != "a" || caps[1].ID != "b" || caps[0].Text != "Hello—there," || caps[1].Text != "world!" {
		t.Fatalf("bad partition: %+v", caps)
	}
	result.Group.SourceWords[2].StartUS = 102_100_000
	if _, err = partitionCaptionAlignmentGroup(*result.Group); err == nil {
		t.Fatal("accepted overlapping words")
	}
}

func TestCaptionPassageExpandsIsolatedCutToVerifiedWords(t *testing.T) {
	g := captionAlignmentGroup{AllowExpansion: true, Segment: Segment{ID: "s", Type: "video", VideoID: "v", SourceInUS: 100_000_000, DurationUS: 3_000_000}, Captions: []Caption{{ID: "c", SegmentID: "s", SourceVideoID: "v", Text: "Hello world", Language: "en", StartUS: 0, EndUS: 3_000_000}}, SourceWords: []Word{{Text: "Hello", StartUS: 99_490_000, EndUS: 100_000_000}, {Text: "world", StartUS: 102_000_000, EndUS: 103_200_000}}}
	s, err := captionGroupVerifiedSegment(g)
	if err != nil {
		t.Fatal(err)
	}
	if s.SourceInUS != 99_490_000 || s.DurationUS != 3_710_000 || s.StartUS != 0 {
		t.Fatalf("bad expanded segment: %+v", s)
	}
	caps, err := partitionCaptionAlignmentGroup(g)
	if err != nil {
		t.Fatal(err)
	}
	if caps[0].StartUS != 0 || caps[0].EndUS != 3_710_000 || caps[0].Words[1].StartUS != 2_510_000 {
		t.Fatalf("bad verified mapping: %+v", caps)
	}
	d := Document{Version: CurrentVersion, FPS: 30, Width: 1080, Height: 1920, Segments: []Segment{g.Segment}, Captions: g.Captions}
	ops := []Operation{{Type: "move_segment", TargetID: "s", DeltaUS: 510_000}, {Type: "trim_segment", TargetID: "s", StartUS: -510_000, EndUS: 3_200_000}, {Type: "upsert_caption", Caption: &caps[0]}, {Type: "upsert_caption", Caption: &caps[0]}}
	after, _, err := Apply(d, ops)
	if err != nil {
		t.Fatal(err)
	}
	if after.Segments[0].StartUS != 0 || after.Segments[0].SourceInUS != 99_490_000 || after.Segments[0].DurationUS != 3_710_000 || after.Captions[0].Alignment != "valid" || after.Captions[0].Words[1].StartUS != 2_510_000 {
		t.Fatalf("bad expansion commit: %+v", after)
	}
	if !captionGroupExpansionSafe(d, g) {
		t.Fatal("isolated cut rejected")
	}
	d.Segments = append(d.Segments, g.Segment)
	if captionGroupExpansionSafe(d, g) {
		t.Fatal("accepted multiple tracks")
	}
	g.AllowExpansion = false
	if _, err = partitionCaptionAlignmentGroup(g); err == nil {
		t.Fatal("expanded unsupported cut")
	}
	g.AllowExpansion = true
	g.SourceWords[0].StartUS = 97_000_000
	if _, err = partitionCaptionAlignmentGroup(g); err == nil {
		t.Fatal("expanded beyond context")
	}
}
