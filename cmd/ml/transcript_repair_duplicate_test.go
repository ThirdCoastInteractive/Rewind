package main

import (
	"errors"
	"testing"

	"thirdcoast.systems/rewind/pkg/captions"
)

func repeatUtterance(start float64) captions.Cue {
	return captions.Cue{Start: start, End: start + 2, Text: "Holy shit.", Words: []captions.Word{
		{Text: "Holy", Start: start + 0.2, End: start + 0.5},
		{Text: "shit.", Start: start + 1, End: start + 1.5},
	}}
}

func repeatSound(start float64, text string) captions.Cue {
	return captions.Cue{Start: start, End: start + 1.7, Text: text, Words: []captions.Word{
		{Text: text, Start: start + 0.1, End: start + 1.5},
	}}
}

func TestFindDisputedRepeatLocally(t *testing.T) {
	a, b := repeatUtterance(12), repeatUtterance(14)
	b.Text = "Holy, shit."
	laughter := repeatSound(12, "[laughs]")
	neighbor := repeatUtterance(8)
	for _, tc := range []struct {
		name         string
		saved, fresh []captions.Cue
		start, end   float64
		index        int
		disputed     bool
	}{
		{"exact", []captions.Cue{a, b}, []captions.Cue{laughter, b}, 12, 16, 0, true},
		{"rounded bounds", []captions.Cue{a, b}, []captions.Cue{laughter, b}, 11.95, 16.15, 0, true},
		{"flag relocated elsewhere in larger pass", []captions.Cue{neighbor, a, b}, []captions.Cue{neighbor, neighbor, b}, 5, 20, 1, true},
		{"genuine repeat", []captions.Cue{a, b}, []captions.Cue{a, b}, 10, 20, -1, false},
		{"partial source cue", []captions.Cue{a, b}, []captions.Cue{b}, 12.1, 16, -1, false},
		{"separated utterances", []captions.Cue{neighbor, b}, []captions.Cue{b}, 5, 20, -1, false},
		{"multiple disputed pairs", []captions.Cue{a, b, repeatUtterance(16)}, nil, 10, 20, -1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i, disputed := disputedRepeat(tc.saved, tc.fresh, tc.start, tc.end)
			if i != tc.index || disputed != tc.disputed {
				t.Fatalf("got %d/%v, want %d/%v", i, disputed, tc.index, tc.disputed)
			}
		})
	}
}

func TestConfirmSoundInsteadOfDuplicate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		event  int
		change func([]captions.Cue, map[float64][]captions.Cue)
		want   bool
	}{
		{"first event", 0, nil, true},
		{"last event", 1, nil, true},
		{"genuine repeat in isolated audio", 0, func(_ []captions.Cue, p map[float64][]captions.Cue) { p[12] = []captions.Cue{repeatUtterance(12)} }, false},
		{"different sounds", 0, func(_ []captions.Cue, p map[float64][]captions.Cue) {
			p[12] = []captions.Cue{repeatSound(12, "[applause]")}
		}, false},
		{"no audio response", 0, func(_ []captions.Cue, p map[float64][]captions.Cue) { p[12] = nil }, false},
		{"extra spoken words", 0, func(_ []captions.Cue, p map[float64][]captions.Cue) { p[12] = append(p[12], repeatUtterance(12)) }, false},
		{"spoken sound name", 0, func(j []captions.Cue, _ map[float64][]captions.Cue) { j[0] = repeatSound(12, "laughs") }, false},
		{"mixed event and speech", 0, func(j []captions.Cue, _ map[float64][]captions.Cue) { j[0] = repeatSound(12, "[laughs] no [laughs]") }, false},
		{"hidden spoken word", 0, func(j []captions.Cue, _ map[float64][]captions.Cue) {
			j[0].Words = append(j[0].Words, captions.Word{Text: "help"})
		}, false},
		{"interchanged joint cue order", 0, func(j []captions.Cue, _ map[float64][]captions.Cue) { j[0], j[1] = j[1], j[0] }, false},
		{"no corroborated word time", 0, func(j []captions.Cue, _ map[float64][]captions.Cue) {
			j[1].Words[1].Start = 14
			j[1].Words[1].End = 14.1
		}, false},
		{"grazing word overlap", 0, func(j []captions.Cue, _ map[float64][]captions.Cue) { j[1].Words[1].Start = 15.48 }, false},
		{"incomplete matching text", 0, func(j []captions.Cue, _ map[float64][]captions.Cue) { j[1].Text = "shit." }, false},
		{"missing timed flagged word", 0, func(j []captions.Cue, _ map[float64][]captions.Cue) { j[1].Words = j[1].Words[:1] }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pair := []captions.Cue{repeatUtterance(12), repeatUtterance(14)}
			joint := []captions.Cue{repeatUtterance(12), repeatUtterance(14)}
			passes := map[float64][]captions.Cue{12: {repeatUtterance(12)}, 14: {repeatUtterance(14)}}
			eventStart := pair[tc.event].Start
			joint[tc.event] = repeatSound(eventStart, "(laughing)")
			passes[eventStart] = []captions.Cue{repeatSound(eventStart, "[laughs]")}
			if tc.change != nil {
				tc.change(joint, passes)
			}
			index, event, err := confirmDuplicateEvent(pair, joint, func(s, e float64) ([]captions.Cue, error) {
				if e != s+2 {
					t.Fatalf("unbounded recognition %v..%v", s, e)
				}
				return passes[s], nil
			})
			if err != nil || (index >= 0) != tc.want || tc.want && (index != tc.event || event.Text != "[laughs]" || event.Start != eventStart) {
				t.Fatalf("index %d, event %v, err %v", index, event, err)
			}
		})
	}
	errASR := errors.New("model unavailable")
	pair := []captions.Cue{repeatUtterance(12), repeatUtterance(14)}
	index, _, err := confirmDuplicateEvent(pair, []captions.Cue{repeatSound(12, "[laughs]"), pair[1]}, func(float64, float64) ([]captions.Cue, error) { return nil, errASR })
	if index >= 0 || !errors.Is(err, errASR) {
		t.Fatalf("lost ASR failure: index %d, err %v", index, err)
	}
}
