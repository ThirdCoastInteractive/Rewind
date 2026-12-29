package stitch

import (
	"fmt"
	"math"
	"sort"

	"thirdcoast.systems/rewind/pkg/ffmpeg"
)

func EffectKinds() []string {
	var kinds []string
	for _, p := range ffmpeg.StitchEffectPresets() {
		kinds = append(kinds, p.Kind)
	}
	return kinds
}

func validateEffects(effects []ffmpeg.TimedEffect) error {
	if len(effects) > 256 {
		return fmt.Errorf("a project supports up to 256 timed effects")
	}
	kinds := EffectKinds()
	seen := map[string]bool{}
	var end int64
	for _, e := range effects {
		if e.ID == "" || seen[e.ID] || !contains(kinds, e.Kind) {
			return fmt.Errorf("invalid visual effect %q (%q)", e.ID, e.Kind)
		}
		limit := int64(8_000_000)
		if e.Kind == "reverse" {
			limit = 2_000_000 // reverse buffers the entire slice in memory
		}
		if e.StartUS < 0 || e.EndUS > maxDocumentUS || e.EndUS <= e.StartUS || e.EndUS-e.StartUS > limit {
			return fmt.Errorf("%s needs a positive range up to %d seconds", e.Kind, limit/1_000_000)
		}
		if e.StartUS < end {
			return fmt.Errorf("timed picture effects cannot overlap")
		}
		seen[e.ID] = true
		end = e.EndUS
	}
	return nil
}

func applyEffect(d *Document, op Operation) (string, error) {
	id := op.TargetID
	for i, effect := range d.Effects {
		if effect.ID == id {
			d.Effects = append(d.Effects[:i], d.Effects[i+1:]...)
			if op.Type == "delete_effect" {
				return id, nil
			}
			break
		}
	}
	if op.Type == "delete_effect" {
		return "", fmt.Errorf("effect missing")
	}
	if op.LengthFrames != 0 {
		if op.EndUS != 0 || op.LengthFrames < 1 || op.LengthFrames > 1920 || d.FPS <= 0 {
			return "", fmt.Errorf("use a positive length_frames or an end_us for the effect")
		}
		op.EndUS = op.StartUS + int64(math.Round(float64(op.LengthFrames)*1e6/d.FPS))
	}
	if op.Parameter != "" && op.Parameter != MarkerBeat {
		return "", fmt.Errorf("effect placement parameter must be beat or empty")
	}
	if op.StartUS < 0 || op.EndUS <= op.StartUS || op.EndUS > maxDocumentUS {
		return "", fmt.Errorf("invalid effect range")
	}
	if op.Parameter == MarkerBeat {
		beat, ok := nearestMarker(d.AudioMarkers, op.StartUS, MarkerBeat, maxDocumentUS)
		if !ok {
			return "", fmt.Errorf("this project has no beat markers")
		}
		op.EndUS = beat + (op.EndUS - op.StartUS)
		op.StartUS = beat
	}
	if op.EndUS > DocumentEndUS(*d) {
		return "", fmt.Errorf("effect ends beyond the project")
	}
	if id == "" {
		id = newID()
	}
	d.Effects = append(d.Effects, ffmpeg.TimedEffect{ID: id, Kind: op.Kind, StartUS: op.StartUS, EndUS: op.EndUS})
	sort.SliceStable(d.Effects, func(i, j int) bool { return d.Effects[i].StartUS < d.Effects[j].StartUS })
	return id, nil
}

func setCutTransition(d *Document, op Operation, changed map[string]bool) error {
	ordered := OrderedSegments(*d)
	for i, current := range ordered {
		if current.ID != op.TargetID {
			continue
		}
		s := findSOn(d, op.TargetID)
		if i == 0 {
			return fmt.Errorf("choose a cut between two clips")
		}
		prev := ordered[i-1]
		var overlap int64
		if op.Transition != nil {
			s.Transition = clone(op.Transition)
			if err := validateTransitionShape(*s); err != nil {
				return err
			}
			overlap = s.Transition.SpanUS()
		} else {
			if s.Transition == nil {
				return nil
			}
			s.Transition = nil
		}
		changed[s.ID] = true
		delta := prev.StartUS + prev.DurationUS - overlap - s.StartUS
		if delta == 0 {
			return nil
		}
		moving := map[string]bool{}
		for _, later := range ordered[i:] {
			moving[later.ID] = true
		}
		for _, c := range d.Captions {
			if moving[c.SegmentID] {
				moving[c.ID] = true
			}
		}
		expandKnown(d, moving)
		for _, earlier := range ordered[:i] {
			if moving[earlier.ID] {
				return fmt.Errorf("a linked group spans this cut")
			}
		}
		return applyKnownDelta(d, moving, delta, changed)
	}
	return fmt.Errorf("segment missing")
}
