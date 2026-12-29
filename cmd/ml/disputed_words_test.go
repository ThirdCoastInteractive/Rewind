package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestDisputedWordUsesUniqueContextInsideOriginalPassage(t *testing.T) {
	raw := []byte(`[{"start":10,"end":15,"text":"a moral fuck, now","words":[{"w":"a","start":11,"end":11.1},{"w":"moral","start":11.1,"end":11.4},{"w":"fuck,","start":10.2,"end":13.5},{"w":"now","start":12.1,"end":12.5}]},{"start":19,"end":20,"text":"later","extra":"keep"}]`)
	var saved []captions.Cue
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	read := func() ([]captions.Cue, error) {
		return []captions.Cue{{Start: 9, End: 15, Words: []captions.Word{
			{Text: "a", Start: 11, End: 11.12}, {Text: "moral", Start: 11.12, End: 11.4}, {Text: "fuck", Start: 11.4, End: 11.7},
		}}}, nil
	}
	updated, n, err := verifyDisputedWords(context.Background(), raw, saved, 10, 15, "", []censor.Options{{Enabled: true}}, read)
	if err != nil || n != 1 {
		t.Fatalf("verified=%d err=%v cues=%s", n, err, updated)
	}
	cues, err := censor.LoadRich(updated)
	if err != nil {
		t.Fatal(err)
	}
	hits := censor.WordHits(cues, censor.Options{Enabled: true})
	if len(hits) != 1 || !hits[0].Aligned || hits[0].Start != 11.4 || hits[0].End != 11.7 || !strings.Contains(string(updated), `"extra":"keep"`) {
		t.Fatal(string(updated), hits)
	}
}

func TestSeparatedSpeechSplitsJoinedWordWithoutTimingOtherVoice(t *testing.T) {
	raw := json.RawMessage(`{"start":5,"end":8,"text":"raging.\"Fuck, if","speaker_note":"overlap","words":[{"text":"raging.\"Fuck,","w":"raging.\"Fuck,","start":5,"end":7,"p":0.8},{"w":"if","start":7,"end":7.2}]}`)
	var cue censor.RichCue
	if err := json.Unmarshal(raw, &cue); err != nil {
		t.Fatal(err)
	}
	slot, part, pieces := disputeLocation(cue, "fuck")
	if slot != 0 || part != 1 || strings.Join(pieces, "") != cue.Words[0].Text {
		t.Fatal(slot, part, pieces)
	}
	a := passageSpan{Start: 6.32, End: 6.56, Score: .55, Following: []string{"you", "if"}}
	b := passageSpan{Start: 6.32, End: 6.60, Score: .71, Following: []string{"you", "if"}}
	span, ok := agreedVoice([]passageSpan{a, b}, cue)
	if !ok {
		t.Fatal("two agreeing, well-scored reads were rejected")
	}
	updated, err := patchDisputedWord(raw, slot, part, pieces, span)
	if err != nil {
		t.Fatal(err)
	}
	var got censor.RichCue
	if err = json.Unmarshal(updated, &got); err != nil {
		t.Fatal(err)
	}
	if got.Text != cue.Text || !strings.Contains(string(updated), "speaker_note") || len(got.Words) != 3 ||
		got.Words[0].Start != nil || got.Words[0].End != nil || !got.Words[1].SourceMeasured || *got.Words[2].Start != 7 {
		t.Fatal(string(updated))
	}
	hits := censor.WordHits([]censor.RichCue{got}, censor.Options{Enabled: true})
	if len(hits) != 1 || !hits[0].Aligned || hits[0].Start != 6.32 || hits[0].End != 6.60 {
		t.Fatal(hits)
	}
	for _, bad := range []passageSpan{
		{Start: 6.12, End: 6.56, Score: .7, Following: b.Following},
		{Start: b.Start, End: b.End, Score: .2, Following: b.Following},
		{Start: b.Start, End: b.End, Score: .7, Following: []string{"the", "other"}},
	} {
		if _, ok := agreedVoice([]passageSpan{a, bad}, cue); ok {
			t.Fatal("accepted conflicting acoustic evidence", bad)
		}
	}
	cue.Text += " Fuck"
	if slot, _, _ := disputeLocation(cue, "fuck"); slot >= 0 {
		t.Fatal("accepted duplicate occurrence")
	}
}
