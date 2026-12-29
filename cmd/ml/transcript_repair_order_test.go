package main

import (
	"encoding/json"
	"testing"

	"thirdcoast.systems/rewind/pkg/captions"
)

func TestRetimeMatchingWordsKeepsUnrelatedChangesWhenPhraseCrossesFlag(t *testing.T) {
	const raw = `[
		{"start":10,"end":13,"text":"alpha beta gamma fuck","words":[
			{"w":"alpha","start":10,"end":10.3},{"w":"beta","start":10.3,"end":10.6},
			{"w":"gamma","start":10.6,"end":11},{"w":"fuck","start":11,"end":11.2}]},
		{"start":13,"end":14,"text":"another good phrase","words":[
			{"w":"another","start":13,"end":13.3},{"w":"good","start":13.3,"end":13.6},
			{"w":"phrase","start":13.6,"end":14}]}
	]`
	var saved []captions.Cue
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		t.Fatal(err)
	}
	fresh := []captions.Cue{
		{Start: 10, End: 13, Words: []captions.Word{
			{Text: "alpha", Start: 10.85, End: 11}, {Text: "beta", Start: 11, End: 11.25}, {Text: "gamma", Start: 11.25, End: 11.5},
		}},
		{Start: 13, End: 14, Words: []captions.Word{
			{Text: "another", Start: 13, End: 13.4}, {Text: "good", Start: 13.4, End: 13.6}, {Text: "phrase", Start: 13.6, End: 14},
		}},
	}
	out, n, err := retimeMatchingWords([]byte(raw), saved, fresh, 10, 14)
	if err != nil || n != 2 {
		t.Fatalf("changed=%d: %v, %s", n, err, out)
	}
	var got []captions.Cue
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	for i, w := range saved[0].Words {
		if got[0].Words[i] != w {
			t.Fatalf("unsafe partial change: %s", out)
		}
	}
	if got[1].Words[1].Start != 13.4 || got[1].Words[1].SourceMeasured {
		t.Fatalf("unexpected independent patch: %s", out)
	}
}
