package ingest

import (
	"testing"
	"thirdcoast.systems/rewind/internal/db"
)

func TestSameTranscriptContentPreservesUnchangedCoverage(t *testing.T) {
	current := &db.VideoTranscript{Format: "vtt", Text: "hello", Raw: "WEBVTT fixture", Cues: []byte(`[{"text":"hello", "end":2, "start":1}]`), Coverage: []byte(`{"complete":true}`)}
	incoming := []byte(`[{"start":1,"end":2,"text":"hello"}]`)
	if !sameTranscriptContent(current, "vtt", "hello", "WEBVTT fixture", incoming) {
		t.Fatal("JSONB ordering/spacing made unchanged transcript dirty")
	}
	for _, changed := range []struct {
		format, text, raw string
		cues              []byte
	}{
		{"srt", "hello", "WEBVTT fixture", incoming},
		{"vtt", "changed", "WEBVTT fixture", incoming},
		{"vtt", "hello", "different raw", incoming},
		{"vtt", "hello", "WEBVTT fixture", []byte(`[{"start":1,"end":3,"text":"hello"}]`)},
	} {
		if sameTranscriptContent(current, changed.format, changed.text, changed.raw, changed.cues) {
			t.Fatal("changed transcript was skipped")
		}
	}
	if sameTranscriptContent(nil, "vtt", "hello", "WEBVTT fixture", incoming) {
		t.Fatal("missing transcript skipped")
	}
	current.Cues = []byte(`broken`)
	if sameTranscriptContent(current, "vtt", "hello", "WEBVTT fixture", incoming) {
		t.Fatal("invalid stored cues skipped repair")
	}
}
