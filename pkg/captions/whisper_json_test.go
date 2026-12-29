package captions

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseWhisperVerboseJSONWordTimes(t *testing.T) {
	raw := []byte(`{"text":" hello world","segments":[{"start":1.2,"end":2.1,"text":" hello world","words":[{"word":" hello","start":1.2,"end":1.6,"probability":0.91},{"word":" world","start":1.6,"end":2.1,"probability":0.88}]}]}`)
	cues, err := ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 1 || len(cues[0].Words) != 2 {
		t.Fatalf("cues = %#v", cues)
	}
	if cues[0].Words[1].Start != 1.6 || cues[0].Words[1].Probability != .88 {
		t.Fatalf("words = %#v", cues[0].Words)
	}
	encoded, err := json.Marshal(cues)
	if err != nil {
		t.Fatal(err)
	}
	var oldCompatible []Cue
	if err := json.Unmarshal([]byte(`[{"start":0,"end":1,"text":"legacy"}]`), &oldCompatible); err != nil {
		t.Fatal(err)
	}
	if len(oldCompatible) != 1 || len(oldCompatible[0].Words) != 0 {
		t.Fatalf("legacy cues = %#v", oldCompatible)
	}
	var roundTrip []Cue
	if err := json.Unmarshal(encoded, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if len(roundTrip[0].Words) != 2 {
		t.Fatalf("word data lost: %s", encoded)
	}
}

func TestParseInstalledWhisperFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "whisper-verbose.json"))
	if err != nil {
		t.Fatal(err)
	}
	cues, err := ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 9 {
		t.Fatalf("got %d cues", len(cues))
	}
	for _, cue := range cues {
		if len(cue.Words) == 0 {
			t.Errorf("cue %q has no word timings", cue.Text)
			continue
		}
		for _, word := range cue.Words {
			if math.IsNaN(word.Start) || math.IsNaN(word.End) || math.IsInf(word.Start, 0) || math.IsInf(word.End, 0) || word.End <= word.Start {
				t.Errorf("word %#v has invalid times in cue %#v", word, cue)
			}
		}
	}
	if got := cues[2].Words[1].Text; got != "Psychic" {
		t.Fatalf("subword pieces joined as %q", got)
	}
}

func TestParseWhisperCppPreservesWordAndSubtokenTiming(t *testing.T) {
	raw := []byte(`{"segments":[{"start":10,"end":11,"text":" we fucking now","tokens":[1,2,3,4],"words":[
		{"word":" we","start":10,"end":10.8,"t_dtw":0},
		{"word":" fuck","start":10.40,"end":10.85,"t_dtw":1},
		{"word":"ing","start":10.85,"end":10.85,"t_dtw":2},
		{"word":" now","start":10.9,"end":10.98,"t_dtw":3}
	]}]}`)
	cues, err := ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 1 || len(cues[0].Words) != 3 {
		t.Fatalf("parsed cues = %#v", cues)
	}
	word := cues[0].Words[1]
	if word.Text != "fucking" || word.Start != 10.40 || word.End != 10.85 {
		t.Fatalf("overlap was rewritten: %#v", word)
	}
	joined := cues[0].Words[2]
	if joined.Text != "now" || joined.Start != 10.9 || joined.End != 10.98 {
		t.Fatalf("subtokens or source timing changed: %#v", cues[0].Words)
	}
}

func TestWhisperDTWUsesNeighboringSpokenWords(t *testing.T) {
	// These tokens share an input-audio clock. Punctuation and subwords are
	// common in both the server's words array and the CLI's tokens array.
	const tokens = `[
		{"text":" oh","start":1.20,"end":1.4,"t_dtw":126},
		{"text":",","start":1.4,"end":1.5,"t_dtw":150},
		{"text":" fuck","start":4.1,"end":4.2,"t_dtw":160},
		{"text":" yeah","start":1.75,"end":2.0,"t_dtw":182},
		{"text":" a","start":2.38,"end":2.45,"t_dtw":240},
		{"text":" fuck","start":6,"end":6,"t_dtw":264},
		{"text":"ing","start":6,"end":6,"t_dtw":270},
		{"text":" little","start":2.74,"end":3.1,"t_dtw":284}
	]`
	for _, raw := range []string{
		`{"segments":[{"start":0,"end":8,"words":` + tokens + `}]}`,
		`{"transcription":[{"offsets":{"from":0,"to":8000},"tokens":` + tokens + `}]}`,
	} {
		cues, err := ParseWhisperJSON([]byte(raw))
		if err != nil || len(cues) != 1 || len(cues[0].Words) != 6 {
			t.Fatalf("cues = %#v, err = %v", cues, err)
		}
		words := cues[0].Words
		if words[1].Start != 1.43 || words[1].End != 1.71 ||
			words[4].Text != "fucking" || words[4].Start != 2.52 || words[4].End != 2.77 {
			t.Fatalf("DTW boundaries = %#v", words)
		}
		if words[2].Start != 1.75 || words[2].End != 2.0 {
			t.Fatalf("word already contained its anchor: %#v", words[2])
		}
	}
}

func TestWhisperDTWKeepsReportedTimeWithoutLocalNeighbors(t *testing.T) {
	for _, points := range [][]dtwPoints{
		{{-1, -1}, {160, 160}, {182, 182}},
		{{126, 126}, {160, 160}, {160, 160}},
		{{126, 126}, {160, 160}, {700, 700}},
	} {
		words := []Word{{Text: "oh"}, {Text: "yes", Start: 4, End: 4.4}, {Text: "now"}}
		applyWhisperDTW(words, points, 0, 8)
		if words[1].Start != 4 || words[1].End != 4.4 {
			t.Fatalf("unusable anchors %v changed word to %#v", points, words[1])
		}
	}
}

func TestWhisperDTWAtCaptionEdges(t *testing.T) {
	const raw = `{"segments":[{"start":1,"end":3,"tokens":[1,2,3,4],"words":[
		{"word":" Fuck","start":1.05,"end":1.4,"t_dtw":198},
		{"word":",","start":1.4,"end":1.6,"t_dtw":208},
		{"word":" these","start":2.08,"end":2.30,"t_dtw":218},
		{"word":" are","start":2.8,"end":3,"t_dtw":234}]}]}`
	cues, err := ParseWhisperJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	words := cues[0].Words
	if math.Abs(words[0].Start-1.88) > 1e-6 || words[0].End != 2.08 || !words[0].DTWCorrected ||
		math.Abs(words[2].Start-2.26) > 1e-6 || math.Abs(words[2].End-2.42) > 1e-6 || !words[2].DTWCorrected {
		t.Fatalf("edge words: %+v", words)
	}
	for _, points := range [][]dtwPoints{{{-1, -1}, {180, 180}}, {{200, 200}, {180, 180}}, {{110, 110}, {250, 250}}, {{90, 90}, {99, 99}}} {
		edges := []Word{{Text: "one", Start: 1.4, End: 1.5}, {Text: "two", Start: 1.6, End: 1.8}}
		applyWhisperDTW(edges, points, 1, 3)
		if edges[0].DTWCorrected || edges[1].DTWCorrected {
			t.Errorf("unusable edge anchors %v modified %v", points, edges)
		}
	}
}

func TestWhisperLongWordKeepsOpenEdgeAndExcludesPause(t *testing.T) {
	raw := []byte(`{"segments":[{"start":0,"end":3,"words":[
		{"word":" Oh","start":0.90,"end":1,"t_dtw":229},
		{"word":" fuck","start":1,"end":3,"t_dtw":253}
	]}]}`)
	cues, err := ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	w := cues[0].Words[1]
	if !w.DTWCorrected || math.Abs(w.Start-2.41) > 1e-6 || w.End != 3 {
		t.Fatalf("word across a pause: %+v", w)
	}
}

func TestWhisperPunctuationDoesNotExtendSpeechIntoSilence(t *testing.T) {
	raw := []byte(`{"segments":[{"start":0,"end":3,"words":[
		{"word":" dick","start":1.27,"end":1.56,"t_dtw":140,"p":0.9},
		{"word":".","start":1.56,"end":2.4,"t_dtw":224,"p":0.1}
	]}]}`)
	cues, err := ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	w := cues[0].Words[0]
	if w.Text != "dick." || w.Start != 1.27 || w.End != 1.56 || w.Probability != .9 {
		t.Fatalf("punctuation changed the spoken word: %+v", w)
	}
}

func TestParseWhisperCLIFullJSONFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "whisper-cli-full.json"))
	if err != nil {
		t.Fatal(err)
	}
	cues, err := ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 5 {
		t.Fatalf("got %d cues", len(cues))
	}
	if cues[0].Start != 0 || cues[0].End != .84 || len(cues[0].Words) == 0 {
		t.Fatalf("first CLI cue = %#v", cues[0])
	}
	for _, cue := range cues {
		for _, word := range cue.Words {
			if word.End <= word.Start || word.Start < cue.Start || word.End > cue.End {
				t.Fatalf("invalid CLI word %#v in cue %#v", word, cue)
			}
		}
	}
}

func TestParseWhisperJSONKeepsAbsoluteWordTimes(t *testing.T) {
	raw := []byte(`{"segments":[{"start":42.16,"end":45.76,"text":"coming around","words":[
		{"word":" coming","start":22527.16,"end":22527.69,"probability":0.91},
		{"word":" ","start":22527.69,"end":22528.10},
		{"word":" around","start":22527.69,"end":22529.05}
	]}]}`)
	cues, err := ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 1 || len(cues[0].Words) != 2 {
		t.Fatalf("cues = %#v", cues)
	}
	if cues[0].Words[0].Text != "coming" || cues[0].Words[1].Text != "around" {
		t.Fatalf("text dropped: %#v", cues[0].Words)
	}
	if cues[0].Words[0].Start != 22527.16 || cues[0].Words[0].End != 22527.69 || cues[0].Words[1].End == cues[0].End {
		t.Fatalf("absolute times clamped: %#v", cues[0].Words)
	}
	encoded, err := json.Marshal(cues[0].Words[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"text":"coming"`) || strings.Contains(string(encoded), `"text":""`) {
		t.Fatalf("stored text = %s", encoded)
	}
}

func TestParseWhisperJSONRejectsUnknownShape(t *testing.T) {
	_, err := ParseWhisperJSON([]byte(`{"language":"en"}`))
	if err == nil || !strings.Contains(err.Error(), "missing transcript fields") {
		t.Fatalf("err = %v", err)
	}
}

func TestParseWhisperJSONRejectsTextWithoutTiming(t *testing.T) {
	if _, err := ParseWhisperJSON([]byte(`{"transcription":[{"text":"spoken words","tokens":[]}]}`)); err == nil {
		t.Fatal("expected text without valid timing to fail")
	}
	if cues, err := ParseWhisperJSON([]byte(`{"transcription":[]}`)); err != nil || len(cues) != 0 {
		t.Fatalf("empty transcription should be valid silence: cues=%#v err=%v", cues, err)
	}
}

func TestParseWhisperJSONSkipsUntimedArtifactBesideTimedCues(t *testing.T) {
	raw := []byte(`{"text":"timed text trailing","segments":[{"start":0,"end":1,"text":"timed text"},{"start":1,"end":1,"text":"trailing"}]}`)
	cues, err := ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 1 || cues[0].Text != "timed text" {
		t.Fatalf("cues = %#v", cues)
	}
}

func TestParseWhisperCppTokenTimestamps(t *testing.T) {
	raw := []byte(`{"segments":[{"offsets":{"from":1000,"to":2500},"text":" They're Psychic","tokens":[1,2,3,4,5],"words":[{"word":" They","start":1.02,"end":1.07,"t_dtw":0,"probability":0.7},{"word":"'re","start":1.07,"end":1.12,"t_dtw":1,"probability":0.8},{"word":" Psych","start":1.3,"end":1.4,"t_dtw":2,"probability":0.9},{"word":"ic","start":1.4,"end":1.5,"t_dtw":3,"probability":0.9},{"word":"!","start":1.5,"end":1.5,"t_dtw":4,"probability":0.1}]}]}`)
	cues, err := ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 1 || cues[0].Start != 1 || cues[0].End != 2.5 || len(cues[0].Words) != 2 {
		t.Fatalf("parsed cues = %#v", cues)
	}
	if cues[0].Words[0].Text != "They're" || cues[0].Words[1].Text != "Psychic" {
		t.Fatalf("token pieces were not joined: %#v", cues[0].Words)
	}
}

func TestParseWhisperCppServerSubtokensAndExplicitWordBoundaries(t *testing.T) {
	serverJSON := []byte(`{"segments":[{"start":0,"end":1,"text":"hello world","tokens":[100,101,102],"words":[
		{"word":"hel","start":0.1,"end":0.2,"t_dtw":0},
		{"word":"lo","start":0.2,"end":0.3,"t_dtw":1},
		{"word":" world","start":0.4,"end":0.8,"t_dtw":2}
	]}]}`)
	serverCues, err := ParseWhisperJSON(serverJSON)
	if err != nil {
		t.Fatal(err)
	}
	if len(serverCues) != 1 || len(serverCues[0].Words) != 2 || serverCues[0].Words[0].Text != "hello" || serverCues[0].Words[1].Text != "world" {
		t.Fatalf("whisper.cpp token words = %#v", serverCues)
	}

	explicitJSON := []byte(`{"segments":[{"start":0,"end":1,"text":"hello shit","words":[
		{"word":"hello","start":0.1,"end":0.3},
		{"word":"shit","start":0.4,"end":0.8}
	]}]}`)
	explicitCues, err := ParseWhisperJSON(explicitJSON)
	if err != nil {
		t.Fatal(err)
	}
	if len(explicitCues) != 1 || len(explicitCues[0].Words) != 2 || explicitCues[0].Words[0].Text != "hello" || explicitCues[0].Words[1].Text != "shit" {
		t.Fatalf("explicit word boundaries collapsed: %#v", explicitCues)
	}
}

func TestParseWhisperJSONDropsSpecialTokensAndKeepsWordTimes(t *testing.T) {
	raw := []byte(`{"segments":[{"start":1,"end":2,"text":" hello world","words":[
		{"word":" hello","start":1.1,"end":1.4},
		{"word":"<|notimestamps|>","start":1.4,"end":1.5},
		{"word":" world","start":1.5,"end":1.9},
		{"word":"[music]","start":1.9,"end":2}
	]}]}`)
	cues, err := ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 1 || len(cues[0].Words) != 2 {
		t.Fatalf("special tokens retained: %#v", cues)
	}
	if cues[0].Words[0].Text != "hello" || cues[0].Words[1].Text != "world" || cues[0].Words[1].Start != 1.5 || cues[0].Words[1].End != 1.9 {
		t.Fatalf("word timings = %#v", cues[0].Words)
	}
	if cues[0].Text != "hello world" {
		t.Fatalf("line = %q", cues[0].Text)
	}
}

func TestParseWhisperJSONPreservesSpeechMissingFromWordTimes(t *testing.T) {
	raw := []byte(`{"segments":[{"start":7635.59,"end":7636.58,"text":"fuck if you're cocked?","words":[
		{"word":" you're","start":7635.72,"end":7636.12},
		{"word":" cocked?","start":7636.13,"end":7636.58}
	]}]}`)
	cues, err := ParseWhisperJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(cues) != 1 || cues[0].Text != "fuck if you're cocked?" || len(cues[0].Words) != 2 {
		t.Fatalf("%#v", cues)
	}
}

func TestWhisperIndependentWordsWithTokenIDs(t *testing.T) {
	cues, err := ParseWhisperJSON([]byte(`{"segments":[
		{"text":"hello world", "start":0, "end":1, "tokens":[1,2],
		 "words":[{"word":"hello","start":0.1,"end":0.35},{"word":"world","start":0.4,"end":0.8}]},
		{"text":"hello world", "start":1, "end":2, "tokens":[1,2,3],
		 "words":[{"word":"hel","start":1.1,"end":1.2},{"word":"lo","start":1.2,"end":1.3},{"word":" world","start":1.4,"end":1.8}]}
	]}`))
	if err != nil || len(cues) != 2 {
		t.Fatalf("parse: %#v, %v", cues, err)
	}
	for _, cue := range cues {
		if len(cue.Words) != 2 || cue.Words[0].Text != "hello" || cue.Words[1].Text != "world" {
			t.Fatalf("word boundaries: %#v", cue)
		}
	}
}

func TestWhisperDocumentWordsPopulateMissingSegments(t *testing.T) {
	cues, err := ParseWhisperJSON([]byte(`{"segments":[
		{"text":"hello", "start":0, "end":1, "words":[{"word":"hello","start":0.1,"end":0.3}]},
		{"text":"world today", "start":1, "end":2, "tokens":[2,3]}
	],"words":[
		{"word":"hello","start":0.2,"end":0.5},
		{"word":"world","start":0.9,"end":1.1},
		{"word":"today","start":1.2,"end":1.8}
	]}`))
	if err != nil || len(cues) != 2 || len(cues[0].Words) != 1 || cues[0].Words[0].Start != 0.1 ||
		len(cues[1].Words) != 2 || cues[1].Words[0].Start != 0.9 || cues[1].Words[1].Text != "today" {
		t.Fatalf("document words assigned to wrong cue: %#v, %v", cues, err)
	}
}
