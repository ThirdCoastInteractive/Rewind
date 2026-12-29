package transcription

import (
	"testing"

	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestOmittedFlaggedWordNeedsBackfill(t *testing.T) {
	omitted := mustCuesNoT([]captions.Cue{{
		Start: 17826.69, End: 17827.88, Text: "bought it. He fucking",
		Words: []captions.Word{{Text: "He", Start: 17826.9, End: 17827.1}},
	}})
	alignableCueJSON := func(raw []byte) bool {
		cues, err := censor.LoadRich(raw)
		if err != nil {
			t.Fatal(err)
		}
		return needsAlignment(cues, censor.Options{Enabled: true})
	}
	if HasMissingWordTiming(omitted) {
		t.Fatal("a nonempty word list was treated as a missing array")
	}
	if !HasUntimedFlaggedWords(omitted) || !NeedsWordTimingBackfill(true, omitted) {
		t.Fatal("omitted flagged word was invisible to repair")
	}
	timed := mustCuesNoT([]captions.Cue{{
		Start: 0, End: 2, Text: "hello",
		Words: []captions.Word{{Text: "hello", Start: 0.2, End: 0.5}},
	}})
	if HasUntimedFlaggedWords(timed) || NeedsWordTimingBackfill(true, timed) || !alignableCueJSON(omitted) || alignableCueJSON(timed) {
		t.Fatal("timed speech was queued, or the omitted cue was not")
	}
}
