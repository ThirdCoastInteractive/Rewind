package censor

import (
	"encoding/json"
	"testing"
)

func TestClipCueJSONKeepsOverlappingCues(t *testing.T) {
	raw := `[
		{"start":0,"end":1,"text":"far"},
		{"start":8,"end":10.5,"text":"cross"},
		{"start":10,"end":12,"text":"hit","words":[{"word":"hit","start":10.2,"end":10.4}]},
		{"start":5,"end":1,"text":"point"}
	]`
	cues := mustClip(t, raw, [][2]float64{{10, 12}, {4.5, 5.5}})
	if len(cues) != 3 || cues[0].Text != "cross" || cues[1].Text != "hit" || cues[2].Text != "point" {
		t.Fatalf("kept %#v", cues)
	}
	if len(cues[1].Words) != 1 || cues[1].Words[0].Start == nil || *cues[1].Words[0].Start != 10.2 {
		t.Fatalf("word time %#v", cues[1].Words)
	}
}

func TestClipCueJSONWrappedObjectAndEmptyWindows(t *testing.T) {
	raw := `{"cues":[{"start":1,"end":2,"text":"a"},{"start":20,"end":21,"text":"b"}]}`
	cues := mustClip(t, raw, [][2]float64{{0, 3}})
	if len(cues) != 1 || cues[0].Text != "a" {
		t.Fatalf("wrapped %#v", cues)
	}
	all := mustClip(t, raw, nil)
	if len(all) != 2 {
		t.Fatalf("empty windows %#v", all)
	}
}

func TestClipCueJSONEmptyAndInvalid(t *testing.T) {
	for _, raw := range []string{"", "   ", "null", "[]"} {
		out, err := ClipCueJSON([]byte(raw), [][2]float64{{0, 1}})
		if err != nil || out != nil {
			t.Fatalf("%q -> %q %v", raw, out, err)
		}
	}
	if _, err := ClipCueJSON([]byte("{"), nil); err == nil {
		t.Fatal("invalid json returned no error")
	}
}

func TestClipCueJSONKeepsUnparseableHead(t *testing.T) {
	raw := `[{"start":"nope","end":1,"text":"keep"},{"start":100,"end":101,"text":"drop"}]`
	out, err := ClipCueJSON([]byte(raw), [][2]float64{{0, 1}})
	if err != nil {
		t.Fatal(err)
	}
	var cues []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(out, &cues); err != nil {
		t.Fatal(err)
	}
	if len(cues) != 1 || cues[0].Text != "keep" {
		t.Fatalf("fail open %#v", cues)
	}
}

func mustClip(t *testing.T, raw string, windows [][2]float64) []RichCue {
	t.Helper()
	out, err := ClipCueJSON([]byte(raw), windows)
	if err != nil {
		t.Fatal(err)
	}
	cues, err := LoadRich(out)
	if err != nil {
		t.Fatal(err)
	}
	return cues
}
