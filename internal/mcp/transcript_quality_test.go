package mcp

import (
	"encoding/json"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestTranscriptInvalidWordsCountsShiftedEmptyToken(t *testing.T) {
	start, end := 45027.16, 22530.76
	raw, err := json.Marshal([]censor.RichCue{{
		Start: 22527.16,
		End:   22530.76,
		Text:  "hello",
		Words: []censor.RichWord{{Text: "", Start: &start, End: &end}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if n := countInvalidTranscriptWords(raw); n != 1 {
		t.Fatalf("invalid_words=%d, want 1", n)
	}
	if n := countInvalidTranscriptWords(nil); n != 0 {
		t.Fatalf("empty cues counted %d", n)
	}
}
