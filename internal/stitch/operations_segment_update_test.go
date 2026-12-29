package stitch

import (
	"encoding/json"
	"strings"
	"testing"
)

func mediaDoc() Document {
	return Document{Version: 1, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{
		{ID: "clip-a", Type: "clip", VideoID: "video-a", ClipID: "clip-a-src", StartUS: 0, SourceInUS: 1_000, DurationUS: 2_000_000},
		{ID: "clip-b", Type: "clip", VideoID: "video-b", ClipID: "clip-b-src", StartUS: 2_000_000, SourceInUS: 50, DurationUS: 2_000_000, GainDB: 1},
	}, Captions: []Caption{{ID: "cap-a", SegmentID: "clip-a", Text: "stay", StartUS: 100_000, EndUS: 400_000}}}
}

func TestUpdateSegmentEditsClipInPlace(t *testing.T) {
	start := int64(1_500_000)
	sourceIn := int64(0)
	duration := int64(1_800_000)
	speed := 1.5
	fade := Transition{Kind: TransitionFade, DurationUS: 500_000}
	look := PictureLook{Preset: "grayscale"}
	n, _, err := Apply(mediaDoc(), []Operation{{
		Type: "update_segment", TargetID: "clip-b",
		Transition: &fade, Look: &look, Speed: &speed,
		SourceInUS: &sourceIn, DurationUS: &duration, SegmentStartUS: &start,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Segments) != 2 || n.Segments[0].ID != "clip-a" || n.Segments[1].ID != "clip-b" {
		t.Fatalf("segment was removed: %#v", n.Segments)
	}
	got := n.Segments[1]
	if got.VideoID != "video-b" || got.ClipID != "clip-b-src" || got.GainDB != 1 {
		t.Fatalf("identity or gain changed: %#v", got)
	}
	if got.Transition == nil || got.Transition.Kind != TransitionFade || got.Transition.DurationUS != 500_000 {
		t.Fatalf("transition: %#v", got.Transition)
	}
	if got.Look == nil || got.Look.Preset != "grayscale" || got.Speed != 1.5 {
		t.Fatalf("look/speed: %#v %v", got.Look, got.Speed)
	}
	if got.SourceInUS != 0 || got.DurationUS != 1_800_000 || got.StartUS != 1_500_000 {
		t.Fatalf("trim/start: %#v", got)
	}
	if n.Segments[0].StartUS != 0 || n.Segments[0].SourceInUS != 1_000 || n.Captions[0].StartUS != 100_000 {
		t.Fatalf("neighbor rippled: %#v caption %#v", n.Segments[0], n.Captions[0])
	}

	for _, typ := range []string{"video", "stitch"} {
		d := mediaDoc()
		d.Segments[1].Type = typ
		rate := 1.5
		out, _, err := Apply(d, []Operation{{Type: "update_segment", TargetID: "clip-b", Speed: &rate}})
		if err != nil || out.Segments[1].Type != typ || out.Segments[1].Speed != 1.5 || len(out.Segments) != 2 {
			t.Fatalf("%s update: %#v %v", typ, out.Segments, err)
		}
	}
}

func TestUpdateSegmentGainStillWorks(t *testing.T) {
	gain := -4.5
	n, _, err := Apply(mediaDoc(), []Operation{{Type: "update_segment", TargetID: "clip-b", GainDB: &gain}})
	if err != nil {
		t.Fatal(err)
	}
	got := n.Segments[1]
	if got.GainDB != -4.5 || got.SourceInUS != 50 || got.DurationUS != 2_000_000 || got.StartUS != 2_000_000 || got.ID != "clip-b" {
		t.Fatalf("gain update: %#v", got)
	}
}

func TestUpdateSegmentTransitionNamesOverlap(t *testing.T) {
	fade := Transition{Kind: TransitionFade, DurationUS: 500_000}
	_, _, err := Apply(mediaDoc(), []Operation{{Type: "update_segment", TargetID: "clip-b", Transition: &fade}})
	if err == nil || !strings.Contains(err.Error(), "clip-b") || !strings.Contains(err.Error(), "needs 500000") {
		t.Fatalf("overlap error: %v", err)
	}
}

func TestUpdateSegmentTitleTextAndLook(t *testing.T) {
	d := Document{Version: 1, FPS: 30, Width: 1280, Height: 720, Segments: []Segment{{
		ID: "card", Type: "title", Text: "Old", DurationUS: 2_000_000,
	}}}
	n, _, err := Apply(d, []Operation{{Type: "update_segment", TargetID: "card", Title: "New card"}})
	if err != nil || len(n.Segments) != 1 || n.Segments[0].Text != "New card" {
		t.Fatalf("title text: %#v %v", n.Segments, err)
	}
	speed := 1.5
	if _, _, err = Apply(d, []Operation{{Type: "update_segment", TargetID: "card", Speed: &speed}}); err == nil || !strings.Contains(err.Error(), "card") || !strings.Contains(err.Error(), "media") {
		t.Fatalf("title speed: %v", err)
	}
	look := PictureLook{Preset: "grayscale"}
	_, _, err = Apply(d, []Operation{{Type: "update_segment", TargetID: "card", Look: &look}})
	if err == nil || !strings.Contains(err.Error(), "card") || !strings.Contains(err.Error(), "look") {
		t.Fatalf("title look: %v", err)
	}
	d.Segments[0].Type = "gap"
	d.Segments[0].ID = "hole"
	_, _, err = Apply(d, []Operation{{Type: "update_segment", TargetID: "hole", Look: &look}})
	if err == nil || !strings.Contains(err.Error(), "hole") || !strings.Contains(err.Error(), "look") {
		t.Fatalf("gap look: %v", err)
	}
}

func TestUpdateSegmentOmittedFieldsStay(t *testing.T) {
	speed := 1.5
	n, _, err := Apply(mediaDoc(), []Operation{{Type: "update_segment", TargetID: "clip-b", Speed: &speed}})
	if err != nil {
		t.Fatal(err)
	}
	got := n.Segments[1]
	if got.Speed != 1.5 || got.SourceInUS != 50 || got.DurationUS != 2_000_000 || got.StartUS != 2_000_000 || got.Look != nil || got.Transition != nil {
		t.Fatalf("omitted fields changed: %#v", got)
	}
	normal := 0.0
	cleared, _, err := Apply(n, []Operation{{Type: "update_segment", TargetID: "clip-b", Speed: &normal}})
	if err != nil || cleared.Segments[1].Speed != 0 {
		t.Fatalf("speed 0: %#v %v", cleared.Segments[1].Speed, err)
	}
	bad := 9.0
	if _, _, err = Apply(n, []Operation{{Type: "update_segment", TargetID: "clip-b", Speed: &bad}}); err == nil || !strings.Contains(err.Error(), "clip-b") || !strings.Contains(err.Error(), "speed") {
		t.Fatalf("bad speed: %v", err)
	}
}

func TestUpdateSegmentClearAndZeroTrim(t *testing.T) {
	start := int64(1_500_000)
	fade := Transition{Kind: TransitionFade, DurationUS: 500_000}
	look := PictureLook{Preset: "grayscale"}
	n, _, err := Apply(mediaDoc(), []Operation{{
		Type: "update_segment", TargetID: "clip-b", Transition: &fade, Look: &look, SegmentStartUS: &start,
	}})
	if err != nil {
		t.Fatal(err)
	}
	sourceIn := int64(0)
	back := int64(2_000_000)
	cleared, _, err := Apply(n, []Operation{{
		Type: "update_segment", TargetID: "clip-b", ClearTransition: true, ClearLook: true, SourceInUS: &sourceIn, SegmentStartUS: &back,
	}})
	if err != nil {
		t.Fatal(err)
	}
	got := cleared.Segments[1]
	if got.Transition != nil || got.Look != nil || got.SourceInUS != 0 || got.StartUS != 2_000_000 || got.ID != "clip-b" {
		t.Fatalf("clear: %#v", got)
	}
	if cleared.Segments[0].StartUS != 0 {
		t.Fatalf("neighbor moved: %#v", cleared.Segments[0])
	}
}

func TestUpdateSegmentJSONStartAndSpeedZero(t *testing.T) {
	var move Operation
	if err := json.Unmarshal([]byte(`{"type":"update_segment","target_id":"clip-b","start_us":0,"speed":0,"source_in_us":0}`), &move); err != nil {
		t.Fatal(err)
	}
	if move.SegmentStartUS == nil || *move.SegmentStartUS != 0 || move.Speed == nil || *move.Speed != 0 || move.SourceInUS == nil || *move.SourceInUS != 0 {
		t.Fatalf("zero pointers: %#v", move)
	}
	d := mediaDoc()
	d.Segments[0].StartUS = 4_000_000
	d.Captions[0].StartUS = 4_100_000
	d.Captions[0].EndUS = 4_400_000
	n, _, err := Apply(d, []Operation{move})
	if err != nil {
		t.Fatal(err)
	}
	got := n.Segments[1]
	if got.StartUS != 0 || got.Speed != 0 || got.SourceInUS != 0 || got.DurationUS != 2_000_000 {
		t.Fatalf("zero apply: %#v", got)
	}
	if n.Segments[0].StartUS != 4_000_000 || n.Segments[0].DurationUS != 2_000_000 || n.Captions[0].StartUS != 4_100_000 {
		t.Fatalf("neighbor rippled: %#v caption %#v", n.Segments[0], n.Captions[0])
	}

	var same Operation
	if err := json.Unmarshal([]byte(`{"type":"update_segment","target_id":"clip-b","speed":1.5}`), &same); err != nil {
		t.Fatal(err)
	}
	if same.SegmentStartUS != nil {
		t.Fatal("omitted start_us was applied")
	}
	held, _, err := Apply(mediaDoc(), []Operation{same})
	if err != nil || held.Segments[1].StartUS != 2_000_000 || held.Segments[1].Speed != 1.5 {
		t.Fatalf("held start: %#v %v", held.Segments[1], err)
	}
}

func TestTrimJSONDoesNotRecordSegmentStart(t *testing.T) {
	var op Operation
	if err := json.Unmarshal([]byte(`{"type":"trim_segment","target_id":"clip-a","start_us":0,"end_us":100}`), &op); err != nil {
		t.Fatal(err)
	}
	if op.SegmentStartUS != nil || op.StartUS != 0 || op.EndUS != 100 {
		t.Fatalf("trim decoded as a move: %#v", op)
	}
	out, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "segment_start_us") {
		t.Fatalf("trim JSON changed: %s", out)
	}
}

func TestUpdateSegmentFirstFadeInRejectsOutUS(t *testing.T) {
	fade := Transition{Kind: TransitionFade, DurationUS: 200_000}
	n, _, err := Apply(mediaDoc(), []Operation{{Type: "update_segment", TargetID: "clip-a", Transition: &fade}})
	if err != nil || n.Segments[0].Transition == nil || n.Segments[0].Transition.DurationUS != 200_000 || len(n.Segments) != 2 {
		t.Fatalf("fade in: %#v %v", n.Segments, err)
	}
	black := Transition{Kind: TransitionFadeBlack, DurationUS: 200_000, OutUS: 50_000}
	_, _, err = Apply(mediaDoc(), []Operation{{Type: "update_segment", TargetID: "clip-a", Transition: &black}})
	if err == nil || !strings.Contains(err.Error(), "clip-a") || !strings.Contains(err.Error(), "out_us") {
		t.Fatalf("out_us: %v", err)
	}
}
