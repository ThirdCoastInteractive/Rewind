package stitch

import (
	"fmt"
	"math"
	"sort"
)

// A region begins on a downbeat. Its exclusive end allows a tempo change
// or phase correction there without duplicating the first beat of the next bar.
func applyBeatGrid(d *Document, op Operation) error {
	if op.StartUS < 0 || op.EndUS <= op.StartUS || op.EndUS > DocumentEndUS(*d) {
		return fmt.Errorf("beat grid needs a nonempty range within the project")
	}
	if op.TrackID != "" || (op.Kind != "" && op.Kind != "clear") {
		return fmt.Errorf("beat grid applies to the sequence and accepts only an empty kind or clear")
	}
	kept := make([]AudioMarker, 0, len(d.AudioMarkers))
	for _, m := range d.AudioMarkers {
		if m.TrackID == "" && markerMatchesSnap(m.Kind, MarkerBeat) && m.TimeUS >= op.StartUS && m.TimeUS < op.EndUS {
			continue
		}
		kept = append(kept, m)
	}
	if op.Kind == "clear" {
		d.AudioMarkers = kept
		return nil
	}
	if op.EndBPM == 0 {
		op.EndBPM = op.BPM
	}
	if op.BeatsPerBar == 0 {
		op.BeatsPerBar = 4
	}
	for _, tempo := range []float64{op.BPM, op.EndBPM} {
		if !finite(tempo) || tempo < 20 || tempo > 400 {
			return fmt.Errorf("beat grid tempo must be between 20 and 400 BPM")
		}
	}
	if op.BeatsPerBar < 1 || op.BeatsPerBar > 16 {
		return fmt.Errorf("beats per bar must be between 1 and 16")
	}
	// Integrate bpm(t) = b + slope*t. Solve n = (b*t + slope*t²/2)/60
	// independently for each beat, avoiding cumulative rounding and cancellation.
	seconds := float64(op.EndUS-op.StartUS) / 1e6
	slope := (op.EndBPM - op.BPM) / seconds
	count := seconds * (op.BPM + op.EndBPM) / 120
	for n := 0; float64(n) < count; n++ {
		tempo := math.Sqrt(op.BPM*op.BPM + 120*slope*float64(n))
		t := 120 * float64(n) / (op.BPM + tempo)
		at := op.StartUS + int64(math.Round(t*1e6))
		if at >= op.EndUS {
			break
		}
		if len(kept) >= maxAudioMarkers {
			return fmt.Errorf("beat grid exceeds %d total audio markers; shorten the range", maxAudioMarkers)
		}
		kind := MarkerBeat
		if n%op.BeatsPerBar == 0 {
			kind = MarkerDownbeat
		}
		kept = append(kept, AudioMarker{ID: newID(), Kind: kind, TimeUS: at, Value: tempo})
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].TimeUS < kept[j].TimeUS })
	d.AudioMarkers = kept
	return nil
}
