package encode

import (
	"testing"

	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestCanonicalCensorChoiceKeepsPitchWhenTimelineHasTheMode(t *testing.T) {
	snapshot := stitch.RenderSnapshot{
		Timeline: stitch.Timeline{CensorMode: "pitch", CensorToneHz: 1000},
		Document: stitch.Document{Settings: stitch.Settings{Censor: &censor.Options{Enabled: true, Mode: "pitch", Pitch: 0.5}}},
	}
	mode, hz, pitch := canonicalCensorChoice(snapshot)
	if mode != "pitch" || hz != 1000 || pitch != 0.5 {
		t.Fatalf("document pitch = %s %v %v", mode, hz, pitch)
	}

	snapshot.Options.Censor = &censor.Options{Enabled: true, Mode: "pitch", Pitch: 1.25}
	mode, hz, pitch = canonicalCensorChoice(snapshot)
	if mode != "pitch" || hz != 1000 || pitch != 1.25 {
		t.Fatalf("options pitch = %s %v %v", mode, hz, pitch)
	}

	snapshot.Timeline.CensorMode = "silence"
	mode, _, pitch = canonicalCensorChoice(snapshot)
	if mode != "silence" || pitch != 0 {
		t.Fatalf("silence pitch = %s %v", mode, pitch)
	}

	snapshot.Timeline.CensorMode = "pitch"
	snapshot.Options.Censor = nil
	snapshot.Document.Settings.Censor = nil
	mode, _, pitch = canonicalCensorChoice(snapshot)
	if mode != "pitch" || pitch != 0.75 {
		t.Fatalf("default pitch = %s %v", mode, pitch)
	}
}
