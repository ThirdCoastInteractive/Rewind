package stitch

import (
	"strings"
	"testing"
)

func cutDoc() Document {
	d := baseDoc()
	d.Segments[1].SourceInUS = 2_000_000
	return d
}

func segByID(d Document, id string) Segment {
	for _, s := range d.Segments {
		if s.ID == id {
			return s
		}
	}
	return Segment{}
}

func TestSplitEditJAndLCuts(t *testing.T) {
	j, _, err := Apply(cutDoc(), []Operation{{Type: "split_edit", TargetID: "a", DeltaUS: -250_000}})
	if err != nil {
		t.Fatal(err)
	}
	a, b := segByID(j, "a"), segByID(j, "b")
	if !a.AudioSplit || a.AudioInUS != 0 || a.AudioOutUS != 9_750_000 {
		t.Fatalf("J outgoing %#v", a)
	}
	if !b.AudioSplit || b.AudioInUS != 1_750_000 || b.AudioOutUS != 7_000_000 {
		t.Fatalf("J incoming %#v", b)
	}
	if a.SoundTimelineStartUS()+a.SoundOutUS()-a.SoundInUS() != b.SoundTimelineStartUS() {
		t.Fatalf("J sound does not meet: A ends %d B starts %d", a.SoundTimelineStartUS()+a.SoundOutUS()-a.SoundInUS(), b.SoundTimelineStartUS())
	}

	l, _, err := Apply(cutDoc(), []Operation{{Type: "split_edit", TargetID: "a", DeltaUS: 250_000}})
	if err != nil {
		t.Fatal(err)
	}
	a, b = segByID(l, "a"), segByID(l, "b")
	if a.AudioOutUS != 10_250_000 || b.AudioInUS != 2_250_000 {
		t.Fatalf("L %#v %#v", a, b)
	}
	if b.SoundTimelineStartUS() != 10_250_000 {
		t.Fatalf("L incoming sound %d", b.SoundTimelineStartUS())
	}

	locked, _, err := Apply(j, []Operation{{Type: "split_edit", TargetID: "a", DeltaUS: 0}})
	if err != nil || segByID(locked, "a").AudioSplit || segByID(locked, "b").AudioSplit {
		t.Fatalf("lock %#v %v", locked.Segments, err)
	}
}

func TestSplitEditRejectsMissingHandleFadeAndGap(t *testing.T) {
	d := baseDoc()
	if _, _, err := Apply(d, []Operation{{Type: "split_edit", TargetID: "a", DeltaUS: -250_000}}); err == nil || !strings.Contains(err.Error(), "not enough media") {
		t.Fatal(err)
	}
	faded := cutDoc()
	faded.Segments[1].Transition = &Transition{Kind: "fade", DurationUS: 500_000}
	faded.Segments[1].StartUS = 9_500_000
	if _, _, err := Apply(faded, []Operation{{Type: "split_edit", TargetID: "a", DeltaUS: -100_000}}); err == nil || !strings.Contains(err.Error(), "picture fade") {
		t.Fatal(err)
	}
	gapped := cutDoc()
	gapped.Segments[1].StartUS = 12_000_000
	if _, _, err := Apply(gapped, []Operation{{Type: "split_edit", TargetID: "a", DeltaUS: -100_000}}); err == nil || !strings.Contains(err.Error(), "hard cut") {
		t.Fatal(err)
	}
	early := cutDoc()
	early.Segments[0].AudioSplit = true
	early.Segments[0].AudioInUS = 0
	early.Segments[0].AudioOutUS = 10_000_000
	early.Segments[0].DurationUS = 1_000_000
	early.Segments[1].StartUS = 1_000_000
	if _, _, err := Apply(early, []Operation{{Type: "split_edit", TargetID: "a", DeltaUS: -1_500_000}}); err == nil || !strings.Contains(err.Error(), "before the project") {
		t.Fatal(err)
	}
}

func TestSlipRollAndSlide(t *testing.T) {
	d := cutDoc()
	d.Segments[0].AudioSplit = true
	d.Segments[0].AudioInUS = 500_000
	d.Segments[0].AudioOutUS = 10_500_000
	slipped, _, err := Apply(d, []Operation{{Type: "slip_segment", TargetID: "a", DeltaUS: 1_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	a := segByID(slipped, "a")
	if a.StartUS != 0 || a.DurationUS != 10_000_000 || a.SourceInUS != 1_000_000 || a.AudioInUS != 1_500_000 || a.AudioOutUS != 11_500_000 {
		t.Fatalf("slip %#v", a)
	}
	if _, _, err := Apply(d, []Operation{{Type: "slip_segment", TargetID: "a", DeltaUS: -600_000}}); err == nil || !strings.Contains(err.Error(), "before the source") {
		t.Fatal(err)
	}

	rolled, _, err := Apply(d, []Operation{{Type: "roll_edit", TargetID: "a", DeltaUS: 1_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	a, b := segByID(rolled, "a"), segByID(rolled, "b")
	if a.DurationUS != 11_000_000 || a.AudioInUS != 500_000 || a.AudioOutUS != 10_500_000 || b.StartUS != 11_000_000 || b.SourceInUS != 3_000_000 || b.DurationUS != 4_000_000 {
		t.Fatalf("roll %#v %#v", a, b)
	}
	if len(rolled.Captions) != 1 || rolled.Captions[0].StartUS != 1_000_000 {
		t.Fatalf("roll moved captions %#v", rolled.Captions)
	}

	third := d
	third.Segments = append(third.Segments, Segment{ID: "tail", Type: "clip", StartUS: 15_000_000, SourceInUS: 4_000_000, DurationUS: 4_000_000})
	slid, _, err := Apply(third, []Operation{{Type: "slide_segment", TargetID: "b", DeltaUS: 1_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	prev, cur, next := segByID(slid, "a"), segByID(slid, "b"), segByID(slid, "tail")
	if prev.DurationUS != 11_000_000 || cur.StartUS != 11_000_000 || cur.SourceInUS != 2_000_000 || cur.DurationUS != 5_000_000 || next.StartUS != 16_000_000 || next.SourceInUS != 5_000_000 || next.DurationUS != 3_000_000 {
		t.Fatalf("slide %#v %#v %#v", prev, cur, next)
	}
	if cur.AudioSplit {
		t.Fatalf("slide changed the moved source %#v", cur)
	}
}

func TestSetAudioRangeAndLock(t *testing.T) {
	n, _, err := Apply(baseDoc(), []Operation{{Type: "set_audio_range", TargetID: "a", StartUS: 1_000_000, EndUS: 4_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	a := segByID(n, "a")
	if !a.AudioSplit || a.AudioInUS != 1_000_000 || a.AudioOutUS != 4_000_000 || a.SourceInUS != 0 {
		t.Fatalf("range %#v", a)
	}
	locked, _, err := Apply(n, []Operation{{Type: "set_audio_range", TargetID: "a", StartUS: 0, EndUS: 10_000_000}})
	if err != nil || segByID(locked, "a").AudioSplit {
		t.Fatalf("equal range should lock %#v %v", segByID(locked, "a"), err)
	}
	if _, _, err := Apply(baseDoc(), []Operation{{Type: "set_audio_range", TargetID: "a", StartUS: 5, EndUS: 5}}); err == nil || !strings.Contains(err.Error(), "positive") {
		t.Fatal(err)
	}
	title := baseDoc()
	title.Segments[0].Type = "title"
	if _, _, err := Apply(title, []Operation{{Type: "split_edit", TargetID: "a", DeltaUS: 100_000}}); err == nil || !strings.Contains(err.Error(), "media") {
		t.Fatal(err)
	}
}

func TestManualCensorMarks(t *testing.T) {
	n, ids, err := Apply(baseDoc(), []Operation{{Type: "upsert_censor_mark", StartUS: 1_000_000, EndUS: 1_400_000}})
	if err != nil || len(n.CensorMarks) != 1 || n.CensorMarks[0].Label != "bleep" || n.CensorMarks[0].ID == "" {
		t.Fatalf("upsert %#v %v %v", n.CensorMarks, ids, err)
	}
	id := n.CensorMarks[0].ID
	again, _, err := Apply(n, []Operation{{Type: "upsert_censor_mark", TargetID: id, StartUS: 2_000_000, EndUS: 2_200_000, Label: "  hello  "}})
	if err != nil || len(again.CensorMarks) != 1 || again.CensorMarks[0].Label != "hello" || again.CensorMarks[0].StartUS != 2_000_000 {
		t.Fatalf("replace %#v %v", again.CensorMarks, err)
	}
	fresh, _, err := Apply(baseDoc(), []Operation{{Type: "upsert_censor_mark", TargetID: "mark-1", StartUS: 0, EndUS: 100_000, Label: "not a swear"}})
	if err != nil || fresh.CensorMarks[0].ID != "mark-1" || fresh.CensorMarks[0].Label != "not a swear" {
		t.Fatalf("explicit id %#v %v", fresh.CensorMarks, err)
	}
	if _, _, err := Apply(fresh, []Operation{{Type: "delete_censor_mark", TargetID: "missing"}}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatal(err)
	}
	gone, _, err := Apply(fresh, []Operation{{Type: "delete_censor_mark", TargetID: "mark-1"}})
	if err != nil || len(gone.CensorMarks) != 0 {
		t.Fatalf("delete %#v %v", gone.CensorMarks, err)
	}
	bad := baseDoc()
	bad.CensorMarks = []CensorMark{{ID: "a", StartUS: 0, EndUS: 1}}
	if err := Validate(bad); err == nil || !strings.Contains(err.Error(), "censor mark") {
		t.Fatal(err)
	}
	early := baseDoc()
	early.Segments[0].AudioSplit = true
	early.Segments[0].AudioInUS = 0
	early.Segments[0].AudioOutUS = 1
	early.Segments[0].SourceInUS = 2
	if err := Validate(early); err == nil || !strings.Contains(err.Error(), "before the project") {
		t.Fatal(err)
	}
}

func TestSplitSegmentDividesAudio(t *testing.T) {
	d := baseDoc()
	d.Segments[0].AudioSplit = true
	d.Segments[0].AudioInUS = 0
	d.Segments[0].AudioOutUS = 12_000_000
	n, _, err := Apply(d, []Operation{{Type: "split_segment", TargetID: "a", DeltaUS: 4_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	left, right := segByID(n, "a"), segByID(n, "a-b")
	if left.AudioSplit || left.DurationUS != 4_000_000 {
		t.Fatalf("left piece %#v", left)
	}
	if !right.AudioSplit || right.SourceInUS != 4_000_000 || right.AudioInUS != 4_000_000 || right.AudioOutUS != 12_000_000 {
		t.Fatalf("right piece %#v", right)
	}

	plain, _, err := Apply(baseDoc(), []Operation{{Type: "split_segment", TargetID: "a", DeltaUS: 4_000_000}})
	if err != nil || segByID(plain, "a").AudioSplit || segByID(plain, "a-b").AudioSplit {
		t.Fatalf("linked split %#v %v", plain.Segments, err)
	}
}

func TestOperationCatalogListsAdvancedCuts(t *testing.T) {
	names := OperationNames()
	for _, name := range []string{"set_audio_range", "lock_audio", "split_edit", "slip_segment", "roll_edit", "slide_segment", "upsert_censor_mark", "delete_censor_mark"} {
		if !strings.Contains(names, name) {
			t.Fatalf("catalog missing %s: %s", name, names)
		}
	}
}

func TestClipSplitAudio(t *testing.T) {
	split, in, out := ClipSplitAudio(true, 2_000_000, 8_000_000, 0, 0, 3_000_000, 7_000_000)
	if !split || in != 3_000_000 || out != 7_000_000 {
		t.Fatalf("clip %v %d %d", split, in, out)
	}
	split, _, _ = ClipSplitAudio(true, 0, 1_000_000, 0, 0, 2_000_000, 3_000_000)
	if split {
		t.Fatal("sound outside the window should clear")
	}
}

func TestProjectTimelineKeepsManualMarksWhenCensorIsOff(t *testing.T) {
	d := baseDoc()
	d.CensorMarks = []CensorMark{{ID: "mark-1", StartUS: 500_000, EndUS: 900_000, Label: "hello"}}
	d.Segments[0].AudioSplit = true
	d.Segments[0].AudioInUS = 1_000_000
	d.Segments[0].AudioOutUS = 9_000_000
	timeline, err := ProjectTimeline(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if timeline.CensorMode != "tone" || timeline.CensorToneHz != 1000 {
		t.Fatalf("mode %q hz %v", timeline.CensorMode, timeline.CensorToneHz)
	}
	if len(timeline.CensorIntervals) != 1 || !timeline.CensorIntervals[0].Manual || timeline.CensorIntervals[0].Word != "hello" {
		t.Fatalf("intervals %#v", timeline.CensorIntervals)
	}
	if !timeline.Segments[0].AudioSplit || timeline.Segments[0].AudioStartUS != 1_000_000 || timeline.Segments[0].AudioEndUS != 9_000_000 {
		t.Fatalf("audio bar %#v", timeline.Segments[0])
	}
}
