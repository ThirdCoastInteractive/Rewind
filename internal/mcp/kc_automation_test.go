package mcp

import "testing"

func TestKCAutomationRejectsUnappliedSpeakerSwitching(t *testing.T) {
	for _, report := range []map[string]any{
		nil,
		{"applied": false, "reason": "no saved speaker turns"},
		{"applied": false, "speakers_without_crop": []string{"Andy"}},
	} {
		if requireActiveSpeakerApplied(report) == nil {
			t.Fatalf("accepted static fallback: %v", report)
		}
	}
	if err := requireActiveSpeakerApplied(map[string]any{"applied": true, "shots": 4}); err != nil {
		t.Fatal(err)
	}
}
