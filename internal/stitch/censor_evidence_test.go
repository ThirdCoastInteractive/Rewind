package stitch

import (
	"encoding/json"
	"testing"

	"thirdcoast.systems/rewind/pkg/censor"
)

func TestStoredWordTimesSkipForcedAlignment(t *testing.T) {
	// A timed flagged word is enough to bleep. Re-aligning it rewrites the
	// transcript, which supersedes the context windows clipping is reading.
	raw := []byte(`[{"start":958,"end":963,"text":"fucking","words":[{"text":"fucking","start":960.93,"end":961.61}]}]`)
	cues, err := censor.LoadRich(raw)
	if err != nil {
		t.Fatal(err)
	}
	tr := &alignmentTranscript{path: "/downloads/source.mp4", lang: "en", mediaStamp: "100:200", baseRaw: raw, cues: cues, align: map[int]struct{}{}}
	opt := censor.Options{Enabled: true, Mode: "tone", PadMS: 60}
	cut := censor.Cut{SourceStart: 953.67, Duration: 27.13}
	if err := selectCensorAlignmentCues(tr, opt, cut); err != nil || len(tr.align) != 0 {
		t.Fatalf("stored word times were sent back to the aligner: %v %v", tr.align, err)
	}
	untimed := []byte(`[{"start":958,"end":963,"text":"fucking"}]`)
	cues, err = censor.LoadRich(untimed)
	if err != nil {
		t.Fatal(err)
	}
	tr = &alignmentTranscript{path: "/downloads/source.mp4", lang: "en", mediaStamp: "100:200", baseRaw: untimed, cues: cues, align: map[int]struct{}{}}
	if err := selectCensorAlignmentCues(tr, opt, cut); err != nil || len(tr.align) != 1 {
		t.Fatalf("untimed flagged word was not selected: %v %v", tr.align, err)
	}
}

func TestCensorEvidenceCanonicalizesJSONBWordOrdering(t *testing.T) {
	var a, b map[string]json.RawMessage
	_ = json.Unmarshal([]byte(`{"text":"fuck","start":1,"end":2,"words":[{"text":"fuck","start":1.1,"end":1.2}]}`), &a)
	_ = json.Unmarshal([]byte(`{"words":[{"end":1.200,"start":1.100,"text":"fuck"}],"end":2.0,"start":1.0,"text":"fuck"}`), &b)
	tr := &alignmentTranscript{path: "source", lang: "en", mediaStamp: "stamp"}
	if censorCueEvidence(a, tr) != censorCueEvidence(b, tr) {
		t.Fatal("JSONB normalization invalidated unchanged evidence")
	}
}

func TestShortCensorCueUsesNeighboringSpeech(t *testing.T) {
	cues := []censor.RichCue{{Start: 8, End: 10, Text: "we told him do it"}, {Start: 10, End: 11, Text: "pussy"}, {Start: 11, End: 14, Text: "he said bet"}}
	text, start, end, prefix, count := censorAlignmentContext(cues, 1, censor.Options{Enabled: true})
	if text != "we told him do it pussy he said bet" || start != 8 || end != 14 || prefix != 5 || count != 1 {
		t.Fatalf("missing speech anchors: %q %v %v %v %v", text, start, end, prefix, count)
	}
}

func TestCensorEvidenceIgnoresUnrelatedRanges(t *testing.T) {
	raw := []byte(`[{"start":10,"end":11,"text":"fuck"}]`)
	cues, _ := censor.LoadRich(raw)
	tr := &alignmentTranscript{baseRaw: raw, cues: cues, align: map[int]struct{}{}}
	if err := selectCensorAlignmentCues(tr, censor.Options{Enabled: true}, censor.Cut{SourceStart: 50, Duration: 5}); err != nil || len(tr.align) != 0 {
		t.Fatalf("unrelated cue selected: %v %v", tr.align, err)
	}
}
