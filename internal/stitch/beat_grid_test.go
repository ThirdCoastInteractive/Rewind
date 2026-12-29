package stitch

import (
	"math"
	"testing"
)

func TestBeatGridConstantAndRamp(t *testing.T) {
	for _, end := range []float64{145, 150, 110} {
		d := trackDoc()
		d.Segments[0].DurationUS = 258_000_000
		op := Operation{Type: "set_beat_grid", StartUS: 123456, EndUS: 257123456, BPM: 145, EndBPM: end, BeatsPerBar: 3}
		got, _, err := Apply(d, []Operation{op})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.AudioMarkers) != int(math.Ceil(257*(145+end)/120)) {
			t.Fatalf("wrong beat count %d", len(got.AudioMarkers))
		}
		for i, m := range got.AudioMarkers {
			seconds := float64(m.TimeUS-op.StartUS) / 1e6
			phase := seconds * (145 + (end-145)*seconds/(2*257)) / 60
			if math.Abs(phase-float64(i)) > 0.000002 || (m.Kind == MarkerDownbeat) != (i%3 == 0) || m.ID == "" {
				t.Fatalf("beat %d, phase %.9f, marker %+v", i, phase, m)
			}
		}
		timeline, err := ProjectTimeline(got, nil)
		if err != nil || len(timeline.AudioMarkers) != len(got.AudioMarkers) {
			t.Fatalf("missing ruler beats %v", err)
		}
	}
}

func TestBeatGridPunchInAndClear(t *testing.T) {
	d := trackDoc()
	d.AudioMarkers = []AudioMarker{
		{ID: "outside", Kind: MarkerDownbeat, TimeUS: 3_000_000},
		{ID: "before", Kind: MarkerBeat, TimeUS: 900000},
		{ID: "old", Kind: MarkerBeat, TimeUS: 1_500_000},
		{ID: "other", TrackID: "music", Kind: MarkerDownbeat, TimeUS: 1_500_000},
		{ID: "hit", Kind: MarkerHit, TimeUS: 1_500_000},
		{ID: "db", Kind: MarkerLoudness, TimeUS: 1_500_000},
		{ID: "cue", Kind: MarkerSection, TimeUS: 1_500_000},
	}
	op := Operation{Type: "set_beat_grid", StartUS: 1_000_000, EndUS: 3_000_000, BPM: 150}
	got, _, err := Apply(d, []Operation{op, op})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.AudioMarkers) != 11 {
		t.Fatalf("exclusive end / double insert %+v", got.AudioMarkers)
	}
	if got.AudioMarkers[1].Kind != MarkerDownbeat || got.AudioMarkers[1].TimeUS != 1_000_000 {
		t.Fatal("anchor")
	}
	op.Kind = "clear"
	got, _, err = Apply(got, []Operation{op})
	if err != nil || len(got.AudioMarkers) != 6 {
		t.Fatalf("clear %v %+v", err, got.AudioMarkers)
	}
	for _, m := range got.AudioMarkers {
		if m.ID == "old" {
			t.Fatal("old beat survived")
		}
	}
}
func TestBeatGridRejectsInvalidInputs(t *testing.T) {
	d := trackDoc()
	d.Segments[0].DurationUS = 1_000_000_000
	for _, op := range []Operation{
		{EndUS: 1000, BPM: math.NaN()}, {EndUS: 1000, BPM: 145, EndBPM: math.Inf(1)},
		{EndUS: 1000, BPM: 145, BeatsPerBar: 17}, {EndUS: 1000, BPM: 401},
		{EndUS: 1000, BPM: 0}, {EndUS: 1000, BPM: 145, StartUS: 1000},
		{EndUS: 1_000_000_001, BPM: 145}, {EndUS: 1_000_000_000, BPM: 400},
		{EndUS: 1000, BPM: 145, TrackID: "other"}, {EndUS: 1000, BPM: 145, Kind: "all"},
	} {
		if err := applyBeatGrid(&d, op); err == nil || len(d.AudioMarkers) > 0 {
			t.Fatalf("accepted or mutated %+v", op)
		}
	}
}
