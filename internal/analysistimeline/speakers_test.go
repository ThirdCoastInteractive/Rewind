package analysistimeline

import (
	"reflect"
	"testing"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestSpeakerIndexConservativeAttribution(t *testing.T) {
	index := NewSpeakerIndex([]Turn{
		{Start: 1, End: 1.4, Speaker: "B"},
		{Start: 0, End: 4, Speaker: "A"},
		{Start: 1, End: 1.4, Speaker: "B"},
		{Start: 5, End: 5.3, Speaker: "C"},
		{Start: 5.1, End: 5.4, Speaker: "C"},
		{Start: 6, End: 6.24, Speaker: "C"},
		{Start: 6.3, End: 6.7, Speaker: "C"},
		{Start: 7, End: 7.01, Speaker: ""},
	})
	for _, tc := range []struct {
		start, end float64
		label      string
		candidates []string
	}{
		{0, 1, "A", []string{"A"}},
		{1, 1.3, "", []string{"A", "B"}},
		{0, 4, "", []string{"A", "B"}},
		{1.4, 3, "A", []string{"A"}},
		{5, 6, "", []string{"C"}},
		{6, 7, "C", []string{"C"}},
		{7, 8, "", nil},
	} {
		got, labels := index.voice(tc.start, tc.end)
		if got != tc.label || !reflect.DeepEqual(labels, tc.candidates) {
			t.Errorf("%+v got %q %v", tc, got, labels)
		}
	}
}

func TestSpeakerIndexPreservesWordsAndAmbiguity(t *testing.T) {
	index := NewSpeakerIndex([]Turn{{Start: 0, End: 1.3, Speaker: "A"}, {Start: 1, End: 3, Speaker: "B"}})
	c := captions.Cue{Start: 0, End: 3, Text: "Wait!  What? OK.", Words: []captions.Word{
		{Start: 0, End: .5, Text: "Wait"}, {Start: .5, End: .7, Text: "!"}, {Start: 1, End: 1.2, Text: "What?"}, {Start: 2, End: 2.3, Text: "OK."},
	}}
	got := index.Attribute(c)
	if got.Speaker != "" || len(got.Spans) != 3 || SpeechText(c.Text, got.Spans) != "[A] Wait! [uncertain] What? [B] OK." {
		t.Fatalf("mixed %+v", got)
	}
	if got.Spans[0].End != .7 || got.Text != c.Text || got.Spans[2].Start != 2 {
		t.Fatal("lost original timing or text")
	}
	for _, words := range [][]captions.Word{nil, c.Words[:2], c.Words[1:]} {
		c2 := c
		c2.Words = words
		if got := index.Attribute(c2); got.Speaker != "" || len(got.Spans) != 0 {
			t.Fatal("partial words", got)
		}
	}
	c.Words[2].Start = .1
	if got := index.Attribute(c); got.Speaker != "" || len(got.Spans) != 0 {
		t.Fatal("reversed words", got)
	}
}

func TestPooledTurnMasksButNeverNamesSpeaker(t *testing.T) {
	index := NewSpeakerIndex([]Turn{{Speaker: "A", Start: 0, End: 1.8}, {Speaker: "B", Start: 1, End: 3, Pooled: true}})
	for _, bounds := range [][2]float64{{0, 2}, {2, 3}, {1, 1.2}} {
		got, labels := index.voice(bounds[0], bounds[1])
		if got != "" {
			t.Errorf("ambiguous speaker %q at %v", got, bounds)
		}
		for _, label := range labels {
			if label == "B" {
				t.Error("pooled label in names")
			}
		}
	}
	if got, _ := index.voice(0, .8); got != "A" {
		t.Errorf("lost independent speech, got %q", got)
	}
}
