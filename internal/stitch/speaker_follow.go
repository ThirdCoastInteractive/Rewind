package stitch

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// FollowTurn is one diarized turn carried on a follow_speakers operation.
// Times are clip-relative seconds, the same clock as CameraShot.
type FollowTurn struct {
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Speaker string  `json:"speaker"`
}

const defaultFollowMinShot = 1.5

// ActiveSpeakerShots builds follow_speakers shots when every speaker has a crop of the same name.
// Turn times are clip-relative seconds. missing lists speaker labels with no named crop.
// When missing is non-empty, crops and shots are empty and no rectangle is invented.
func ActiveSpeakerShots(layout *TeaserLayout, turns []FollowTurn, minShot float64) ([]CameraCrop, []CameraShot, []string, error) {
	seen := map[string]struct{}{}
	for _, turn := range turns {
		name := strings.TrimSpace(turn.Speaker)
		if name == "" || turn.End <= turn.Start {
			continue
		}
		seen[name] = struct{}{}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil, nil, nil, nil
	}
	named := map[string]TeaserCrop{}
	if layout != nil {
		for _, crop := range layout.Crops {
			name := strings.TrimSpace(crop.Name)
			if name != "" {
				named[name] = crop
			}
		}
	}
	var missing []string
	for _, name := range names {
		if _, ok := named[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, nil, missing, nil
	}
	crops := make([]CameraCrop, 0, len(layout.Crops))
	for i, crop := range layout.Crops {
		crops = append(crops, CameraCrop{
			ID: fmt.Sprintf("crop-%d", i+1), Name: strings.TrimSpace(crop.Name),
			X: crop.X, Y: crop.Y, Width: crop.Width, Height: crop.Height,
		})
	}
	shots := buildFollowShots(turns, crops, minShot)
	if err := validateCameraCrops(crops); err != nil {
		return nil, nil, nil, err
	}
	if err := validateCameraShots(shots, crops); err != nil {
		return nil, nil, nil, err
	}
	return crops, shots, nil, nil
}

type followSpan struct {
	start  float64
	end    float64
	cropID string
}

func applyFollowSpeakers(doc *Document, op Operation) error {
	if doc == nil || op.TargetID == "" {
		return errSegmentMissing
	}
	var seg *Segment
	for i := range doc.Segments {
		if doc.Segments[i].ID == op.TargetID {
			seg = &doc.Segments[i]
			break
		}
	}
	if seg == nil {
		return errSegmentMissing
	}
	if seg.Type == "title" || seg.Type == "gap" {
		return errMulticamMedia
	}
	crops := seg.Crops
	if len(op.Crops) > 0 {
		crops = clone(op.Crops)
	}
	if err := validateCameraCrops(crops); err != nil {
		return err
	}
	minShot := op.MinShot
	if minShot <= 0 {
		minShot = defaultFollowMinShot
	}
	shots := buildFollowShots(op.Turns, crops, minShot)
	if err := validateCameraShots(shots, crops); err != nil {
		return err
	}
	if len(op.Crops) > 0 {
		seg.Crops = crops
	}
	seg.Shots = shots
	return nil
}

var (
	errSegmentMissing = errString("segment missing")
	errMulticamMedia  = errString("multicam is only supported for media segments")
)

type errString string

func (e errString) Error() string { return string(e) }

func buildFollowShots(turns []FollowTurn, crops []CameraCrop, minShot float64) []CameraShot {
	valid := make([]FollowTurn, 0, len(turns))
	times := make([]float64, 0, len(turns)*2)
	for _, turn := range turns {
		turn.Speaker = strings.TrimSpace(turn.Speaker)
		if turn.Speaker == "" || turn.End <= turn.Start || math.IsNaN(turn.Start) || math.IsNaN(turn.End) || math.IsInf(turn.Start, 0) || math.IsInf(turn.End, 0) {
			continue
		}
		valid = append(valid, turn)
		times = append(times, turn.Start, turn.End)
	}
	if len(valid) == 0 {
		return nil
	}
	sort.Float64s(times)
	uniq := times[:0]
	for _, t := range times {
		if len(uniq) == 0 || t-uniq[len(uniq)-1] > 1e-9 {
			uniq = append(uniq, t)
		}
	}
	times = uniq
	var raw []followSpan
	active := ""
	for i := 0; i < len(times)-1; i++ {
		start, end := times[i], times[i+1]
		if end <= start {
			continue
		}
		mid := (start + end) / 2
		speakers := speakersAt(valid, mid)
		cropID := ""
		switch {
		case len(speakers) >= 2:
			if id, ok := cropIDByName(crops, "two_shot"); ok {
				cropID = id
			} else {
				cropID = active
			}
		case len(speakers) == 1:
			if id, ok := cropIDByName(crops, speakers[0]); ok {
				cropID = id
			}
		}
		if cropID == "" {
			continue
		}
		active = cropID
		if len(raw) > 0 && raw[len(raw)-1].cropID == cropID && math.Abs(raw[len(raw)-1].end-start) < 1e-6 {
			raw[len(raw)-1].end = end
			continue
		}
		raw = append(raw, followSpan{start: start, end: end, cropID: cropID})
	}
	raw = enforceMinShot(raw, minShot)
	shots := make([]CameraShot, len(raw))
	for i, span := range raw {
		shots[i] = CameraShot{CropID: span.cropID, Start: span.start, End: span.end}
	}
	return shots
}

func speakersAt(turns []FollowTurn, t float64) []string {
	seen := map[string]bool{}
	var speakers []string
	for _, turn := range turns {
		if turn.Start <= t && t < turn.End && !seen[turn.Speaker] {
			seen[turn.Speaker] = true
			speakers = append(speakers, turn.Speaker)
		}
	}
	return speakers
}

func cropIDByName(crops []CameraCrop, name string) (string, bool) {
	name = strings.TrimSpace(name)
	for _, crop := range crops {
		if strings.TrimSpace(crop.Name) == name && crop.ID != "" {
			return crop.ID, true
		}
	}
	return "", false
}

func enforceMinShot(in []followSpan, minShot float64) []followSpan {
	spans := append([]followSpan(nil), in...)
	if len(spans) == 0 {
		return nil
	}
	total := spans[len(spans)-1].end - spans[0].start
	if total < minShot-1e-9 {
		return []followSpan{{start: spans[0].start, end: spans[len(spans)-1].end, cropID: spans[0].cropID}}
	}
	for pass := 0; pass < len(in)*4+2; pass++ {
		short := -1
		for i := range spans {
			if spans[i].end-spans[i].start < minShot-1e-9 {
				short = i
				break
			}
		}
		if short < 0 {
			break
		}
		if short < len(spans)-1 {
			need := minShot - (spans[short].end - spans[short].start)
			room := spans[short+1].end - spans[short+1].start
			take := need
			if take > room {
				take = room
			}
			spans[short].end += take
			spans[short+1].start += take
			if spans[short+1].end-spans[short+1].start <= 1e-9 {
				spans = append(spans[:short+1], spans[short+2:]...)
			}
			continue
		}
		if short == 0 {
			break
		}
		need := minShot - (spans[short].end - spans[short].start)
		room := spans[short-1].end - spans[short-1].start
		take := need
		if take > room {
			take = room
		}
		spans[short].start -= take
		spans[short-1].end -= take
		if spans[short-1].end-spans[short-1].start <= 1e-9 {
			spans = append(spans[:short-1], spans[short:]...)
		}
	}
	out := make([]followSpan, 0, len(spans))
	for _, span := range spans {
		if span.end <= span.start+1e-9 {
			continue
		}
		if len(out) > 0 && out[len(out)-1].cropID == span.cropID && math.Abs(out[len(out)-1].end-span.start) < 1e-6 {
			out[len(out)-1].end = span.end
			continue
		}
		out = append(out, span)
	}
	return out
}

func insertSegmentAfter(segments []Segment, afterID string, second Segment) []Segment {
	idx := len(segments)
	for i := range segments {
		if segments[i].ID == afterID {
			idx = i + 1
			break
		}
	}
	out := make([]Segment, len(segments)+1)
	copy(out, segments[:idx])
	out[idx] = second
	copy(out[idx+1:], segments[idx:])
	return out
}
