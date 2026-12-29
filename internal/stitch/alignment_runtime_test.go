package stitch

import (
	"testing"
	"thirdcoast.systems/rewind/internal/alignment"
)

func TestCaptionAlignmentVerifiedContextExpandsEstimatedBounds(t *testing.T) {
	d := baseDoc()
	d.Captions = nil
	d.Segments = []Segment{{ID: "s", Type: "video", VideoID: "v", StartUS: 5_000_000, SourceInUS: 100_000_000, DurationUS: 5_000_000}}
	c := Caption{ID: "c", SegmentID: "s", SourceVideoID: "v", Language: "en", Text: "hello", StartUS: 6_000_000, EndUS: 7_000_000, SourceStartUS: 101_000_000, SourceEndUS: 102_000_000}
	result, err := captionAlignmentResult(AlignmentClaim{}, alignment.Result{Words: []alignment.Word{{Text: "hello", StartUS: 100_750_000, EndUS: 102_250_000}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := captionFromSourceWords(d, c, result.SourceWords)
	if err != nil {
		t.Fatal(err)
	}
	if got.StartUS != 5_750_000 || got.EndUS != 7_250_000 || got.SourceStartUS != 100_750_000 || got.SourceEndUS != 102_250_000 {
		t.Fatalf("wrong mapping: %+v", got)
	}
	if _, err = captionFromSourceWords(d, c, []Word{{Text: "hello", StartUS: 99_900_000, EndUS: 102_250_000}}); err == nil {
		t.Fatal("accepted outside segment")
	}
	d.Captions = []Caption{{ID: "previous", SegmentID: "s", Language: "en", Alignment: "valid", StartUS: 5_000_000, Words: []Word{{StartUS: 5_000_000, EndUS: 5_800_000}}}}
	if _, err = captionFromSourceWords(d, c, result.SourceWords); err == nil {
		t.Fatal("crossed verified neighbor")
	}
}
