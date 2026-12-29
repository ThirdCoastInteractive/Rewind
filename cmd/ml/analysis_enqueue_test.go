package main

import (
	"testing"

	"thirdcoast.systems/rewind/internal/db"
)

func TestTranscriptReadyForEnrichedContextRequiresKnownCompleteDuration(t *testing.T) {
	tr := &db.VideoTranscript{
		Coverage: []byte(`[[0,100]]`),
		Cues:     []byte(`[{"start":0,"end":100,"text":"speech"}]`),
	}
	if transcriptReadyForEnrichedContext(0, tr) {
		t.Fatal("unknown duration must not allow enriched context enqueue")
	}
	if !transcriptReadyForEnrichedContext(100, tr) {
		t.Fatal("complete transcript with known duration should allow enriched context enqueue")
	}
}

func TestContextEvidenceReadyWaitsForSpeakersAndSound(t *testing.T) {
	if contextEvidenceReady(true, false, true, true) {
		t.Fatal("context queued before speaker turns were stored")
	}
	if contextEvidenceReady(true, true, true, false) {
		t.Fatal("context queued before sound events were stored")
	}
	if !contextEvidenceReady(true, true, true, true) {
		t.Fatal("stored speakers and sound events should allow the one context job")
	}
	if !contextEvidenceReady(false, false, false, false) {
		t.Fatal("turned-off speakers and sound events should not block context")
	}
	if !contextEvidenceReady(false, false, true, true) {
		t.Fatal("turned-off speakers should not block context once sound events are stored")
	}
}
