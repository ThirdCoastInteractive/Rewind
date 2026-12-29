package stitch

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRemoveSegmentRipplesLaterSegmentsAndCaptions(t *testing.T) {
	d := baseDoc()
	d.Segments = append(d.Segments, Segment{ID: "c", Type: "clip", StartUS: 15_000_000, DurationUS: 5_000_000})
	d.Captions = []Caption{
		{ID: "ca", SegmentID: "a", Text: "on a", StartUS: 1_000_000, EndUS: 2_000_000},
		{ID: "cb", SegmentID: "b", Text: "on b", StartUS: 11_000_000, EndUS: 12_000_000, Words: []Word{{Text: "on", StartUS: 11_200_000, EndUS: 11_500_000}}},
		{ID: "cc", SegmentID: "c", Text: "on c", StartUS: 16_000_000, EndUS: 18_000_000, Words: []Word{{Text: "on", StartUS: 16_100_000, EndUS: 16_400_000}}},
		{ID: "float", Text: "loose", StartUS: 16_500_000, EndUS: 17_000_000},
	}

	n, _, err := Apply(d, []Operation{{Type: "remove_segment", TargetID: "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if ids := segmentIDs(n.Segments); !sameIDs(ids, []string{"a", "c"}) {
		t.Fatalf("ids after remove b: %v", ids)
	}
	if n.Segments[0].ID != "a" || n.Segments[0].StartUS != 0 || n.Segments[1].ID != "c" || n.Segments[1].StartUS != 10_000_000 {
		t.Fatalf("ripple b: %#v", n.Segments)
	}
	byID := captionsByID(n.Captions)
	if _, ok := byID["cb"]; ok {
		t.Fatal("removed segment kept its caption")
	}
	ca, cc, loose := byID["ca"], byID["cc"], byID["float"]
	if ca.StartUS != 1_000_000 || ca.EndUS != 2_000_000 {
		t.Fatalf("earlier caption moved: %#v", ca)
	}
	if cc.SegmentID != "c" || cc.StartUS != 11_000_000 || cc.EndUS != 13_000_000 || cc.Words[0].StartUS != 11_100_000 || cc.Words[0].EndUS != 11_400_000 {
		t.Fatalf("later caption: %#v", cc)
	}
	if loose.StartUS != 11_500_000 || loose.EndUS != 12_000_000 {
		t.Fatalf("loose caption: %#v", loose)
	}

	n, _, err = Apply(d, []Operation{{Type: "remove_segment", TargetID: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if n.Segments[0].ID != "b" || n.Segments[0].StartUS != 0 || n.Segments[1].ID != "c" || n.Segments[1].StartUS != 5_000_000 {
		t.Fatalf("ripple a: %#v", n.Segments)
	}
	byID = captionsByID(n.Captions)
	if _, ok := byID["ca"]; ok {
		t.Fatal("removed caption survived")
	}
	cb := byID["cb"]
	if cb.ID != "cb" || cb.StartUS != 1_000_000 || cb.EndUS != 2_000_000 || cb.Words[0].StartUS != 1_200_000 || cb.Words[0].EndUS != 1_500_000 {
		t.Fatalf("caption on b: %#v", cb)
	}
	cc = byID["cc"]
	if cc.StartUS != 6_000_000 || cc.EndUS != 8_000_000 || cc.Words[0].StartUS != 6_100_000 {
		t.Fatalf("caption on c: %#v", cc)
	}

	off := false
	n, _, err = Apply(d, []Operation{{Type: "remove_segment", TargetID: "a", Ripple: &off}})
	if err != nil {
		t.Fatal(err)
	}
	if n.Segments[0].ID != "b" || n.Segments[0].StartUS != 10_000_000 || n.Captions[0].ID != "cb" || n.Captions[0].StartUS != 11_000_000 {
		t.Fatalf("ripple off: segments %#v captions %#v", n.Segments, n.Captions)
	}
}

func TestSplitSegmentIDsStayStable(t *testing.T) {
	d := baseDoc()
	d.Captions = append(d.Captions,
		Caption{ID: "late", SegmentID: "a", Text: "late", StartUS: 9_000_000, EndUS: 9_500_000},
		Caption{ID: "cross", SegmentID: "a", Text: "cross", StartUS: 4_000_000, EndUS: 6_000_000},
	)
	first, _, err := Apply(d, []Operation{{Type: "split_segment", TargetID: "a", DeltaUS: 8_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	if ids := segmentIDs(first.Segments); !sameIDs(ids, []string{"a", "a-b", "b"}) {
		t.Fatalf("first split: %v", ids)
	}
	right := segmentByID(first.Segments, "a-b")
	if right.StartUS != 8_000_000 || right.SourceInUS != 8_000_000 || right.DurationUS != 2_000_000 {
		t.Fatalf("first right piece: %#v", right)
	}
	late := captionByID(first.Captions, "late")
	if late.ID != "late" || late.SegmentID != "a-b" {
		t.Fatalf("late caption reassigned: %#v", late)
	}
	before := segmentIDs(first.Segments)
	second, _, err := Apply(first, []Operation{{Type: "split_segment", TargetID: "a", DeltaUS: 5_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	if ids := segmentIDs(second.Segments); !sameIDs(ids, []string{"a", "a-b2", "a-b", "b"}) {
		t.Fatalf("second split: %v", ids)
	}
	if !orderPreserved(before, segmentIDs(second.Segments)) {
		t.Fatalf("existing ids shuffled: before %v after %v", before, segmentIDs(second.Segments))
	}
	kept := segmentByID(second.Segments, "a-b")
	if kept.StartUS != right.StartUS || kept.SourceInUS != right.SourceInUS || kept.DurationUS != right.DurationUS {
		t.Fatalf("a-b changed: %#v", kept)
	}
	if captionByID(second.Captions, "late").SegmentID != "a-b" {
		t.Fatalf("late caption id moved: %#v", second.Captions)
	}
	third, _, err := Apply(second, []Operation{{Type: "split_segment", TargetID: "a", DeltaUS: 2_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	if ids := segmentIDs(third.Segments); !sameIDs(ids, []string{"a", "a-b3", "a-b2", "a-b", "b"}) {
		t.Fatalf("third split: %v", ids)
	}
	if !orderPreserved(segmentIDs(second.Segments), segmentIDs(third.Segments)) {
		t.Fatalf("third split shuffled: %v", segmentIDs(third.Segments))
	}
	if segmentByID(third.Segments, "a-b").DurationUS != 2_000_000 || segmentByID(third.Segments, "a-b2").SourceInUS != 5_000_000 {
		t.Fatalf("earlier pieces changed: %#v", third.Segments)
	}
	seen := map[string]bool{}
	for _, s := range third.Segments {
		if seen[s.ID] {
			t.Fatalf("duplicate id %s", s.ID)
		}
		seen[s.ID] = true
	}
	for _, c := range third.Captions {
		if seen[c.ID] {
			t.Fatalf("split reused caption id %s", c.ID)
		}
	}

	taken := baseDoc()
	taken.Captions = append(taken.Captions, Caption{ID: "a-b", SegmentID: "b", Text: "taken", StartUS: 11_000_000, EndUS: 12_000_000})
	n, _, err := Apply(taken, []Operation{{Type: "split_segment", TargetID: "a", DeltaUS: 4_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	if ids := segmentIDs(n.Segments); !sameIDs(ids, []string{"a", "a-b2", "b"}) {
		t.Fatalf("taken suffix: %v", ids)
	}
	held := captionByID(n.Captions, "a-b")
	if held.Text != "taken" || held.SegmentID != "b" || held.StartUS != 11_000_000 {
		t.Fatalf("existing caption id reused: %#v", held)
	}
}

func TestUpdateTitleCardTextStyleAndGain(t *testing.T) {
	d := Document{Version: 1, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{
		ID: "t", Type: "title", Text: "Old", DurationUS: 4_000_000,
		Legacy: json.RawMessage(`{"font":"UnifrakturCook","font_size":72,"bg_color":"#000000","text_color":"#ffffff"}`),
	}}}
	legacy := json.RawMessage(`{"text":"New","subtitle":"Ben Avery","font":"UnifrakturCook","font_size":96,"text_color":"#f4e7c5","bg_color":"#111111","position":"bottom-center"}`)
	n, _, err := Apply(d, []Operation{{Type: "update_segment", TargetID: "t", Segment: &Segment{Legacy: legacy}}})
	if err != nil || n.Segments[0].Text != "New" {
		t.Fatalf("text: %#v %v", n.Segments, err)
	}
	var style map[string]any
	if err = json.Unmarshal(n.Segments[0].Legacy, &style); err != nil {
		t.Fatal(err)
	}
	if style["subtitle"] != "Ben Avery" || style["position"] != "bottom-center" || style["text_color"] != "#f4e7c5" || style["bg_color"] != "#111111" || style["font"] != "UnifrakturCook" {
		t.Fatalf("style %#v", style)
	}
	if style["font_size"] != float64(96) {
		t.Fatalf("font_size %#v", style["font_size"])
	}
	cleared := json.RawMessage(`{"text":""}`)
	n, _, err = Apply(n, []Operation{{Type: "update_segment", TargetID: "t", Segment: &Segment{Legacy: cleared}}})
	if err != nil || n.Segments[0].Text != "" {
		t.Fatalf("clear: %#v %v", n.Segments[0], err)
	}
	if err = json.Unmarshal(n.Segments[0].Legacy, &style); err != nil || style["font"] != "UnifrakturCook" {
		t.Fatalf("style dropped on clear: %#v %v", style, err)
	}
	gain := 3.5
	n, _, err = Apply(d, []Operation{{Type: "update_segment", TargetID: "t", GainDB: &gain}})
	if err != nil || n.Segments[0].GainDB != 3.5 || n.Segments[0].Text != "Old" {
		t.Fatalf("title gain: %#v %v", n.Segments[0], err)
	}
	clipStyle := json.RawMessage(`{"font":"x"}`)
	if _, _, err = Apply(baseDoc(), []Operation{{Type: "update_segment", TargetID: "a", Segment: &Segment{Legacy: clipStyle}}}); err == nil {
		t.Fatal("clip accepted title style")
	}
	unity := 0.0
	hot := 24.0
	cold := -60.0
	n, _, err = Apply(baseDoc(), []Operation{{Type: "update_segment", TargetID: "a", GainDB: &unity}})
	if err != nil || n.Segments[0].GainDB != 0 {
		t.Fatalf("unity %#v %v", n.Segments[0], err)
	}
	n, _, err = Apply(baseDoc(), []Operation{{Type: "update_segment", TargetID: "a", GainDB: &hot}})
	if err != nil || n.Segments[0].GainDB != 24 {
		t.Fatalf("max %#v %v", n.Segments[0].GainDB, err)
	}
	n, _, err = Apply(baseDoc(), []Operation{{Type: "update_segment", TargetID: "b", GainDB: &cold}})
	if err != nil || n.Segments[1].GainDB != -60 {
		t.Fatalf("min %#v %v", n.Segments[1].GainDB, err)
	}
	tooHot := 24.1
	if _, _, err = Apply(baseDoc(), []Operation{{Type: "update_segment", TargetID: "a", GainDB: &tooHot}}); err == nil {
		t.Fatal("accepted gain above 24")
	}
}

func segmentIDs(segments []Segment) []string {
	out := make([]string, len(segments))
	for i, segment := range segments {
		out[i] = segment.ID
	}
	return out
}

func sameIDs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func orderPreserved(before, after []string) bool {
	i := 0
	for _, id := range after {
		if i < len(before) && id == before[i] {
			i++
		}
	}
	return i == len(before)
}

func segmentByID(segments []Segment, id string) Segment {
	for _, segment := range segments {
		if segment.ID == id {
			return segment
		}
	}
	return Segment{}
}

func captionsByID(captions []Caption) map[string]Caption {
	out := make(map[string]Caption, len(captions))
	for _, caption := range captions {
		out[caption.ID] = caption
	}
	return out
}

func captionByID(captions []Caption, id string) Caption {
	return captionsByID(captions)[id]
}

func TestRemoveSegmentCleansCaptionGroupsAndKeepsIndependentOverlays(t *testing.T) {
	d := baseDoc()
	d.Captions = append(d.Captions, Caption{ID: "c2", SegmentID: "a", Text: "second", StartUS: 2000000, EndUS: 3000000})
	d.Overlays = append(d.Overlays, Overlay{ID: "o2", Kind: "text", StartUS: 0, EndUS: 1000000, Opacity: 1})
	d.TimingLinks = []Group{{ID: "keep", Members: []string{"a", "c", "b", "o"}}, {ID: "drop", Members: []string{"c2", "o2"}}}
	d.PositionGroups = []Group{{ID: "position", Members: []string{"o", "o2"}}}
	off := false
	n, changed, err := Apply(d, []Operation{{Type: "remove_segment", TargetID: "a", Ripple: &off}})
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Captions) != 0 || len(n.TimingLinks) != 1 || !sameIDs(n.TimingLinks[0].Members, []string{"b", "o"}) {
		t.Fatalf("dangling groups/captions: %#v %#v", n.TimingLinks, n.Captions)
	}
	if len(n.Overlays) != 2 || len(n.PositionGroups) != 1 {
		t.Fatal("independent overlays were removed")
	}
	for _, id := range []string{"a", "c", "c2", "keep", "drop"} {
		found := false
		for _, got := range changed {
			if got == id {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing changed item %s", id)
		}
	}
}

func TestRemoveAndReplaceSegmentWithoutRipple(t *testing.T) {
	d := baseDoc()
	off := false
	n, _, err := Apply(d, []Operation{{Type: "remove_segment", TargetID: "a", Ripple: &off}, {Type: "insert_segment", Segment: &Segment{ID: "replacement", Type: "title", Text: "Hello", DurationUS: 10000000}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Segments) != 2 || n.Segments[0].ID != "b" || n.Segments[0].StartUS != 10000000 {
		t.Fatalf("later segment moved: %#v", n.Segments)
	}
	_, _, err = Apply(d, []Operation{{Type: "remove_segment", TargetID: "a"}, {Type: "insert_segment", Segment: &Segment{ID: "replacement", Type: "title", DurationUS: 10000000}}})
	if err == nil || !strings.Contains(err.Error(), "b [0,5000000)") || !strings.Contains(err.Error(), "replacement [0,10000000)") {
		t.Fatalf("missing actionable overlap ranges: %v", err)
	}
}

func TestTitleCardUpdateCanonicalAndLegacyPrecedence(t *testing.T) {
	d := Document{Version: 1, FPS: 30, Width: 1920, Height: 1080, Segments: []Segment{{ID: "card", Type: "title", Text: "Old", DurationUS: 4000000, Legacy: json.RawMessage(`null`)}}}
	n, _, err := Apply(d, []Operation{{Type: "update_segment", TargetID: "card", Title: "Title wins", Segment: &Segment{Text: "Canonical", Legacy: json.RawMessage(`{"text":"Legacy","font_size":56}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	var legacy map[string]any
	if err = json.Unmarshal(n.Segments[0].Legacy, &legacy); err != nil {
		t.Fatal(err)
	}
	if n.Segments[0].Text != "Title wins" || legacy["text"] != "Title wins" || legacy["title"] != "Title wins" || legacy["font_size"] != float64(56) {
		t.Fatalf("title fields diverged: %#v %#v", n.Segments[0], legacy)
	}
}
