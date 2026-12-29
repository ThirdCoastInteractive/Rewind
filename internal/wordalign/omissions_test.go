package wordalign

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestOmissionAfterRejectedPlacement(t *testing.T) {
	raw := []byte(`[{"start":1,"end":2,"text":"give me that fucking plank","words":[
		{"text":"give","start":1,"end":1.2,"speaker":"A"},
		{"text":"me","start":1.2,"end":1.4},{"text":"that","start":1.4,"end":1.9}]},
		{"start":2,"end":4,"text":"now"}]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	score := .9
	words := []alignment.Word{
		{Text: "give", StartUS: 1000000, EndUS: 1200000},
		{Text: "me", StartUS: 1200000, EndUS: 1400000},
		{Text: "that", StartUS: 1400000, EndUS: 1900000},
		{Text: "fucking", StartUS: 2310000, EndUS: 2500000, Score: &score},
		{Text: "plank", StartUS: 2520000, EndUS: 2900000},
		{Text: "now", StartUS: 3000000, EndUS: 3200000},
	}
	for _, disagree := range []bool{false, true} {
		second := append([]alignment.Word(nil), words...)
		if disagree {
			second[3].StartUS += 120000
		}
		m := wordCheckFixture{scriptedAligner: scriptedAligner{result: alignment.Result{Words: words[:5]}},
			windowMeasurements: windowMeasurements{150000: words, 500000: second}}
		tr := &Transcript{Path: "/downloads/test.mp4", Lang: "en", BaseRaw: raw, Cues: cues, Align: map[int]struct{}{0: {}}}
		err := AlignCues(context.Background(), m, tr, censorOn())
		if disagree {
			if !errors.Is(err, ErrUnconfirmedWord) {
				t.Fatalf("accepted conflicting readings: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		got, err := censor.LoadRich(tr.Aligned)
		if err != nil || len(got[0].Words) != 4 || !got[0].Words[3].SourceMeasured ||
			!bytes.Contains(tr.Aligned, []byte(`"speaker":"A"`)) || censor.CueNeedsAlignment(got[0], censorOn()) || SameText(raw, tr.Aligned) != nil {
			t.Fatalf("incorrect repair: %s, %v", tr.Aligned, err)
		}
	}
}
