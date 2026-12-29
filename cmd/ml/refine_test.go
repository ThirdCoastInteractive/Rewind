package main

import (
	"testing"
	"thirdcoast.systems/rewind/internal/analysistimeline"
)

func TestRefineShortBoundsPreservesCueAndExtendsReaction(t *testing.T) {
	events := []analysistimeline.Event{{Start: 18.1, End: 19.5, Kind: "laugh", ScorePeak: 0.8}}
	start, end, _, reason, ok := refineShortBounds(10, 18.5, 10, 18, nil, events, nil, nil)
	if !ok || start > 10 || end < 18 || reason != "audio_reaction_extension" {
		t.Fatalf("got %.2f-%.2f %s ok=%v", start, end, reason, ok)
	}
	if end < 19.6 || end > 19.8 {
		t.Fatalf("reaction tail end %.2f, want about 19.7", end)
	}
}

func TestRefineShortBoundsEnforcesEightToFortyFiveSeconds(t *testing.T) {
	for _, tc := range []struct {
		name       string
		start, end float64
		wantOK     bool
	}{{"eight", 0.1, 8.2, true}, {"forty-five", 0, 45, true}, {"over-forty-five", 0, 45.1, false}} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, _, ok := refineShortBounds(tc.start, tc.end, tc.start, tc.end, nil, nil, nil, nil)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v want %v", ok, tc.wantOK)
			}
		})
	}
}

func TestRefineShortBoundsKeepsOriginalForOversizedSpeakerActivity(t *testing.T) {
	turns := []analysistimeline.Turn{{Start: 6, End: 15, Speaker: "speaker_0"}}
	start, end, _, reason, ok := refineShortBounds(10, 20, 10, 18, turns, nil, nil, nil)
	if ok || start != 10 || end != 20 || reason != "kept_original_extension_limit" {
		t.Fatalf("got %.2f-%.2f %s ok=%v", start, end, reason, ok)
	}
}
