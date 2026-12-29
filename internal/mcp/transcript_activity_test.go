package mcp

import (
	"testing"

	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/speakeridentity"
	"thirdcoast.systems/rewind/pkg/captions"
)

func TestUntimedCueReportsOnlyKnownActivity(t *testing.T) {
	cues := []captions.Cue{{Start: 1, End: 9, Text: "a longer untimed caption"}}
	turns := []analysistimeline.Turn{{Start: 0, End: 3, Speaker: "unknown"}, {Start: 3, End: 6, Speaker: "known"}, {Start: 6, End: 10, Speaker: "unknown"}}
	ids := map[string]speakeridentity.Identity{"known": {Speaker: "known", DisplayName: "Andy", IsAuto: true, MatchScore: .94}}
	out := attachCueSpeakers(cues, turns, ids, false, nil)
	if len(out) != 1 || out[0].Person != "" || out[0].Text != cues[0].Text || len(out[0].Spans) != 0 || len(out[0].Activity) != 1 {
		t.Fatalf("attributed whole cue or hid evidence: %+v", out)
	}
	a := out[0].Activity[0]
	if a.Start != 3 || a.End != 6 || a.Person != "Andy" {
		t.Fatal(a)
	}
}
