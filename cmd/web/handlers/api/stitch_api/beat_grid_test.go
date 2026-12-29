package stitch_api

import (
	"net/url"
	"testing"
)

func TestBeatGridForm(t *testing.T) {
	c := settingsContext(t, url.Values{
		"action": {"set_beat_grid"}, "expected_revision": {"9"}, "start_seconds": {"1.234567"},
		"end_seconds": {"6.2"}, "bpm": {"145.25"}, "end_bpm": {"150"}, "beats_per_bar": {"3"},
	})
	var signals editorSignals
	if err := editorReadSignals(c, &signals); err != nil {
		t.Fatal(err)
	}
	op, _, err := editorOperation(signals)
	if err != nil || op.Type != "set_beat_grid" || op.StartUS != 1234567 || op.EndUS != 6200000 || op.BPM != 145.25 || op.EndBPM != 150 || op.BeatsPerBar != 3 {
		t.Fatalf("beat grid form %+v %v", op, err)
	}
}
