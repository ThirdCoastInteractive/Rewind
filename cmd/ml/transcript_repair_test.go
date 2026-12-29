package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestRepairMeasuresSplitCompoundFromWhisperJSON(t *testing.T) {
	const saved = `[{"start":0,"end":4,"text":"It's this sandbag.","words":[{"w":"It's","start":0,"end":0.62},{"w":"this","start":0.62,"end":1.24},{"w":"sandbag.","start":0.2,"end":3.8}]}]`
	const fresh = `{"transcription":[{"offsets":{"from":0,"to":2740},"text":"It's his sand bag.","tokens":[{"text":" It","start":0,"end":0.33,"t_dtw":122},{"text":"'s","start":0.33,"end":0.66,"t_dtw":136},{"text":" his","start":0.66,"end":1.15,"t_dtw":158},{"text":" sand","start":1.15,"end":1.83,"t_dtw":188},{"text":" bag","start":1.83,"end":2.33,"t_dtw":230},{"text":".","start":2.49,"end":2.74,"t_dtw":254}]}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"valid","words":[{"text":"It's","start":0.84,"end":1.26,"score":0.65},{"text":"this","start":1.33,"end":1.53,"score":0.55},{"text":"sand","start":1.67,"end":1.99,"score":0.90},{"text":"bag","start":2.05,"end":2.32,"score":0.62}]}`))
	}))
	defer server.Close()
	t.Setenv("ALIGNMENT_URL", server.URL)
	var previous []captions.Cue
	if err := json.Unmarshal([]byte(saved), &previous); err != nil {
		t.Fatal(err)
	}
	cues, err := captions.ParseWhisperJSON([]byte(fresh))
	if err != nil {
		t.Fatal(err)
	}
	raw, changed, err := retimeSplitFlags(context.Background(), "source", "en", []byte(saved), previous, cues, 0, 4, []censor.Options{{Enabled: true, Extra: "sandbag"}})
	if err != nil || changed != 1 || !strings.Contains(string(raw), `"source_measured":true`) {
		t.Fatalf("repair changed %d words: %v, recognition %+v", changed, err, cues)
	}
}

func TestRangeRepairPreservesOtherCueMetadata(t *testing.T) {
	const source = `[{"start":1,"end":2,"text":"before","censor_alignment":"receipt"},{"start":2,"end":3,"text":"old"},{"start":3,"end":4,"text":"after","words":[{"w":"after","speaker_id":9223372036854775807}]}]`
	var previous []captions.Cue
	if err := json.Unmarshal([]byte(source), &previous); err != nil {
		t.Fatal(err)
	}
	raw, text, err := spliceTranscriptRepair([]byte(source), previous, []captions.Cue{{Start: 2, End: 3, Text: "new"}}, 2, 3)
	if err != nil || !strings.Contains(string(raw), `"censor_alignment":"receipt"`) || !strings.Contains(string(raw), `"speaker_id":9223372036854775807`) || strings.Contains(text, "old") || !strings.Contains(text, "new") {
		t.Fatalf("splice %s, text %q: %v", raw, text, err)
	}
}

func TestRetimingKeepsDisputedSpeechAndMetadata(t *testing.T) {
	const raw = `[{"start":10,"end":15,"speaker":"A","text":"Fuck these are fucking bad","words":[{"w":"Fuck","start":10.1,"end":10.3,"speaker_id":9223372036854775807},{"w":"these","start":10.3,"end":10.9},{"w":"are","start":10.9,"end":11.5},{"w":"fucking","start":12,"end":13},{"w":"bad","start":13,"end":14}]}]`
	var old []captions.Cue
	if err := json.Unmarshal([]byte(raw), &old); err != nil {
		t.Fatal(err)
	}
	fresh := []captions.Cue{{Start: 10, End: 15, Text: "Fuck, these are really bad", Words: []captions.Word{
		{Text: "fuck,", Start: 10.8, End: 11}, {Text: "these", Start: 11, End: 11.2}, {Text: "are", Start: 11.2, End: 11.4},
		{Text: "really", Start: 12.1, End: 13.1}, {Text: "bad", Start: 13.1, End: 14.1},
	}}}
	out, n, err := retimeMatchingWords([]byte(raw), old, fresh, 10, 15)
	if err != nil || n != 3 {
		t.Fatalf("retimed %d: %v", n, err)
	}
	var got []captions.Cue
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got[0].Text != old[0].Text || got[0].Words[0].Start != 10.8 || got[0].Words[3] != old[0].Words[3] ||
		!strings.Contains(string(out), `"speaker_id":9223372036854775807`) || !strings.Contains(string(out), `"speaker":"A"`) {
		t.Fatalf("updated cues %s", out)
	}
	for _, tc := range []struct {
		name       string
		fresh      []captions.Cue
		start, end float64
	}{
		{"repeated", append(fresh, fresh...), 10, 15}, {"crosses range", fresh, 10.2, 15}, {"no temporal overlap", fresh, 20, 25},
	} {
		_, n, err := retimeMatchingWords([]byte(raw), old, tc.fresh, tc.start, tc.end)
		if n != 0 || err != nil {
			t.Errorf("%s: retimed %d: %v", tc.name, n, err)
		}
	}
}

func TestRepairTranscriptAcceptsCompletedExplicitCoverage(t *testing.T) {
	transcript := &db.VideoTranscript{
		Coverage: []byte(`[[0,26685]]`),
		Cues:     []byte(`[]`),
	}
	if !repairTranscriptComplete(26685, transcript) {
		t.Fatal("full explicit transcript coverage should satisfy repair prerequisite")
	}
	transcript.Coverage = []byte(`[[0,26000]]`)
	if repairTranscriptComplete(26685, transcript) {
		t.Fatal("transcript missing the final 685 seconds should not satisfy repair prerequisite")
	}
}

func TestRejectedTranscriptCannotReintroducePauseOrReplaceMeasuredWord(t *testing.T) {
	const raw = `[{"start":10,"end":15,"text":"oh fuck yeah","words":[{"w":"oh","start":10.1,"end":10.3,"source_measured":true},{"w":"fuck","start":12.3,"end":12.5},{"w":"yeah","start":13.1,"end":13.3}]}]`
	var old []captions.Cue
	if err := json.Unmarshal([]byte(raw), &old); err != nil {
		t.Fatal(err)
	}
	fresh := []captions.Cue{{Start: 10, End: 15, Words: []captions.Word{
		{Text: "oh", Start: 10.6, End: 10.8}, {Text: "fuck", Start: 10.8, End: 12.5}, {Text: "yeah", Start: 13.1, End: 13.3},
	}}}
	_, changed, err := retimeMatchingWords([]byte(raw), old, fresh, 10, 15)
	if err != nil || changed != 0 {
		t.Fatalf("updated %d words: %v", changed, err)
	}
}

func TestOffsetRepairCuePreservesAbsoluteWordTimes(t *testing.T) {
	cue := captions.Cue{
		Start: 2.1,
		End:   3.4,
		Text:  "repair words",
		Words: []captions.Word{
			{Text: "repair", Start: 2.2, End: 2.7},
			{Text: "words", Start: 2.8, End: 3.3},
		},
	}
	got := offsetRepairCue(cue, 2190, 2490)
	if got.Start != 2192.1 || got.End != 2193.4 || len(got.Words) != 2 {
		t.Fatalf("offset cue = %#v", got)
	}
	if got.Words[0].Start != 2192.2 || got.Words[0].End != 2192.7 || got.Words[1].Start != 2192.8 || got.Words[1].End != 2193.3 {
		t.Fatalf("word times were not shifted to source timeline: %#v", got.Words)
	}
}

func TestRepairReadsWordTimedJSONAndOffsetsNonzeroChunk(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "repair.json")
	vttPath := filepath.Join(dir, "repair.vtt")
	raw := `{"segments":[{"start":2.1,"end":3.4,"text":" repair words","words":[{"word":" repair","start":2.2,"end":2.7},{"word":" words","start":2.8,"end":3.3}]}]}`
	if err := os.WriteFile(jsonPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := readCaptionOutput(jsonPath, vttPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Cues) != 1 || len(doc.Cues[0].Words) != 2 {
		t.Fatalf("repair JSON output lost word timings: %#v", doc.Cues)
	}
	got := offsetRepairCue(doc.Cues[0], 2190, 2490)
	if got.Start != 2192.1 || got.Words[0].Start != 2192.2 || got.Words[0].End != 2192.7 || got.Words[1].Start != 2192.8 {
		t.Fatalf("repair chunk word times were not shifted to source time: %#v", got)
	}
}
