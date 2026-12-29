package stitch

import (
	"fmt"
	"math"
	"strings"
)

const (
	maxAudioMarkers = 4000
	// MarkerBeat is a detected pulse.
	MarkerBeat = "beat"
	// MarkerDownbeat is every fourth detected beat. It is not a transcribed bar.
	MarkerDownbeat = "downbeat"
	// MarkerHit is an onset. It is not separated into kick and snare.
	MarkerHit = "hit"
	// MarkerLoudness is an approximate dBFS sample, not LUFS.
	MarkerLoudness = "loudness"
	// MarkerSection is a caller-supplied song section.
	MarkerSection = "section"
)

// AudioMarker is a project-timeline point stored on the stitch document.
// TrackID empty means the sequence. Value is BPM on beat markers and dBFS on loudness markers.
type AudioMarker struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	TimeUS  int64   `json:"time_us"`
	EndUS   int64   `json:"end_us,omitempty"`
	Label   string  `json:"label,omitempty"`
	Value   float64 `json:"value,omitempty"`
	TrackID string  `json:"track_id,omitempty"`
}

func knownMarkerKind(kind string) bool {
	switch kind {
	case MarkerBeat, MarkerDownbeat, MarkerHit, MarkerLoudness, MarkerSection:
		return true
	default:
		return false
	}
}

func validateAudioMarkers(markers []AudioMarker) error {
	if len(markers) > maxAudioMarkers {
		return fmt.Errorf("too many audio markers")
	}
	seen := map[string]bool{}
	for _, marker := range markers {
		if marker.ID == "" || seen[marker.ID] {
			return fmt.Errorf("duplicate or empty audio marker id")
		}
		seen[marker.ID] = true
		if !knownMarkerKind(marker.Kind) {
			return fmt.Errorf("audio marker %s kind must be beat, downbeat, hit, loudness, or section", marker.ID)
		}
		if marker.TimeUS < 0 || marker.TimeUS > maxDocumentUS {
			return fmt.Errorf("audio marker %s time is out of range", marker.ID)
		}
		if marker.EndUS != 0 && (marker.EndUS <= marker.TimeUS || marker.EndUS > maxDocumentUS) {
			return fmt.Errorf("audio marker %s range is invalid", marker.ID)
		}
		if !finite(marker.Value) {
			return fmt.Errorf("audio marker %s value must be finite", marker.ID)
		}
	}
	return nil
}

func markerInScope(marker AudioMarker, trackID, kind string) bool {
	if trackID == "" && kind == "" {
		return true
	}
	if trackID != "" && marker.TrackID != trackID {
		return false
	}
	if kind != "" && marker.Kind != kind {
		return false
	}
	return trackID != "" || kind != ""
}

func applySetAudioMarkers(d *Document, op Operation) (string, error) {
	trackID := strings.TrimSpace(op.TrackID)
	kind := strings.TrimSpace(op.Kind)
	kept := make([]AudioMarker, 0, len(d.AudioMarkers))
	for _, marker := range d.AudioMarkers {
		if markerInScope(marker, trackID, kind) {
			continue
		}
		kept = append(kept, marker)
	}
	for _, marker := range op.Markers {
		if marker.ID == "" {
			marker.ID = newID()
		}
		if trackID != "" && marker.TrackID == "" {
			marker.TrackID = trackID
		}
		if kind != "" && marker.Kind == "" {
			marker.Kind = kind
		}
		kept = append(kept, marker)
	}
	d.AudioMarkers = kept
	if trackID != "" {
		return trackID, nil
	}
	return "audio_markers", nil
}

func applySnapToMarker(d *Document, op Operation) (string, error) {
	edge := strings.TrimSpace(op.Parameter)
	if edge != "start" && edge != "end" {
		return "", fmt.Errorf("snap_to_marker parameter must be start or end")
	}
	kind := strings.TrimSpace(op.Kind)
	if kind == "" {
		kind = MarkerBeat
	}
	if kind != MarkerBeat && kind != MarkerHit && kind != MarkerDownbeat {
		return "", fmt.Errorf("snap_to_marker kind must be beat, downbeat, or hit")
	}
	maxShift := op.DeltaUS
	if maxShift <= 0 {
		maxShift = 500_000
	}
	if maxShift > 5_000_000 {
		return "", fmt.Errorf("snap_to_marker delta_us must be at most 5000000")
	}
	if seg := findSOn(d, op.TargetID); seg != nil {
		return snapSegmentEdge(seg, d.AudioMarkers, edge, kind, maxShift)
	}
	clip := findTrackClip(d, op.TargetID)
	if clip == nil {
		return "", fmt.Errorf("snap target %s not found", op.TargetID)
	}
	return snapClipEdge(clip, d.AudioMarkers, edge, kind, maxShift)
}

func findSOn(d *Document, id string) *Segment {
	for i := range d.Segments {
		if d.Segments[i].ID == id {
			return &d.Segments[i]
		}
	}
	return nil
}

func snapSegmentEdge(seg *Segment, markers []AudioMarker, edge, kind string, maxShift int64) (string, error) {
	at := seg.StartUS
	if edge == "end" {
		at = seg.StartUS + seg.DurationUS
	}
	hit, ok := nearestMarker(markers, at, kind, maxShift)
	if !ok {
		return "", fmt.Errorf("no %s marker within %d microseconds", kind, maxShift)
	}
	if edge == "start" {
		seg.StartUS = hit
		return seg.ID, nil
	}
	if hit <= seg.StartUS {
		return "", fmt.Errorf("marker is not after the segment start")
	}
	seg.DurationUS = hit - seg.StartUS
	return seg.ID, nil
}

func snapClipEdge(clip *TrackClip, markers []AudioMarker, edge, kind string, maxShift int64) (string, error) {
	at := clip.StartUS
	if edge == "end" {
		at = clip.StartUS + clip.DurationUS
	}
	hit, ok := nearestMarker(markers, at, kind, maxShift)
	if !ok {
		return "", fmt.Errorf("no %s marker within %d microseconds", kind, maxShift)
	}
	if edge == "start" {
		clip.StartUS = hit
		return clip.ID, nil
	}
	if hit <= clip.StartUS {
		return "", fmt.Errorf("marker is not after the clip start")
	}
	clip.DurationUS = hit - clip.StartUS
	clip.Volume = TrimAutomation(clip.Volume, 0, clip.DurationUS)
	if clip.EQ != nil {
		for i := range clip.EQ.Bands {
			clip.EQ.Bands[i].Gain = TrimAutomation(clip.EQ.Bands[i].Gain, 0, clip.DurationUS)
		}
	}
	return clip.ID, nil
}

func nearestMarker(markers []AudioMarker, at int64, kind string, maxShift int64) (int64, bool) {
	best := int64(math.MaxInt64)
	var found int64
	ok := false
	for _, marker := range markers {
		if !markerMatchesSnap(marker.Kind, kind) {
			continue
		}
		delta := marker.TimeUS - at
		if delta < 0 {
			delta = -delta
		}
		if delta > maxShift || delta >= best {
			continue
		}
		best = delta
		found = marker.TimeUS
		ok = true
	}
	return found, ok
}

func markerMatchesSnap(markerKind, want string) bool {
	if want == MarkerBeat {
		return markerKind == MarkerBeat || markerKind == MarkerDownbeat
	}
	return markerKind == want
}

func applyNormalizeTrack(d *Document, op Operation) (string, error) {
	gain, err := normalizeGain(op)
	if err != nil {
		return "", err
	}
	if clip := findTrackClip(d, op.TargetID); clip != nil {
		clip.GainDB = gain
		return clip.ID, nil
	}
	track := findTrack(d, op.TargetID)
	if track == nil {
		return "", fmt.Errorf("track %s not found", op.TargetID)
	}
	track.GainDB = gain
	return track.ID, nil
}

// DetectBeatMarkers estimates a tempo from waveform peaks.
// bucket is the peak spacing in seconds. originUS is added to every marker time.
// Downbeats are every fourth beat. Hits are strong onsets. Loudness values are dBFS, not LUFS.
// Song sections, stems, and kick versus snare are not detected.
func DetectBeatMarkers(peaks []int16, bucket float64, originUS int64) (bpm float64, markers []AudioMarker) {
	if len(peaks) < 8 || bucket <= 0 {
		return 0, nil
	}
	onset := make([]float64, len(peaks))
	var sum float64
	for i := range peaks {
		amp := math.Abs(float64(peaks[i]))
		if i > 0 {
			prev := math.Abs(float64(peaks[i-1]))
			if amp > prev {
				onset[i] = amp - prev
			}
		}
		sum += onset[i]
	}
	mean := sum / float64(len(onset))
	var variance float64
	for _, v := range onset {
		delta := v - mean
		variance += delta * delta
	}
	std := math.Sqrt(variance / float64(len(onset)))
	minLag := int(math.Round((60.0 / 180.0) / bucket))
	maxLag := int(math.Round((60.0 / 70.0) / bucket))
	if minLag < 1 {
		minLag = 1
	}
	if maxLag >= len(onset) {
		maxLag = len(onset) - 1
	}
	if maxLag <= minLag {
		return 0, loudnessMarkers(peaks, bucket, originUS)
	}
	bestLag := minLag
	bestScore := -1.0
	for lag := minLag; lag <= maxLag; lag++ {
		var score float64
		for i := lag; i < len(onset); i++ {
			score += onset[i] * onset[i-lag]
		}
		if score > bestScore {
			bestScore = score
			bestLag = lag
		}
	}
	if bestScore <= 0 {
		return 0, loudnessMarkers(peaks, bucket, originUS)
	}
	bestPhase := 0
	bestPhaseScore := -1.0
	for phase := 0; phase < bestLag; phase++ {
		var score float64
		for i := phase; i < len(onset); i += bestLag {
			score += onset[i]
		}
		if score > bestPhaseScore {
			bestPhaseScore = score
			bestPhase = phase
		}
	}
	bpm = 60.0 / (float64(bestLag) * bucket)
	var beatTimes []int64
	for i, n := bestPhase, 0; i < len(onset) && n < maxAudioMarkers/4; i, n = i+bestLag, n+1 {
		beatTimes = append(beatTimes, originUS+int64(math.Round(float64(i)*bucket*1e6)))
	}
	for i, at := range beatTimes {
		kind := MarkerBeat
		if i%4 == 0 {
			kind = MarkerDownbeat
		}
		markers = append(markers, AudioMarker{Kind: kind, TimeUS: at, Value: bpm})
	}
	hitCut := mean + 2*std
	for i, v := range onset {
		if v < hitCut || v <= 0 {
			continue
		}
		at := originUS + int64(math.Round(float64(i)*bucket*1e6))
		if _, closeBeat := nearestMarker(markers, at, MarkerBeat, int64(bucket*1e6)); closeBeat {
			continue
		}
		markers = append(markers, AudioMarker{Kind: MarkerHit, TimeUS: at, Value: v / 32767})
		if len(markers) >= maxAudioMarkers-len(peaks)/max(1, int(1/bucket)) {
			break
		}
	}
	markers = append(markers, loudnessMarkers(peaks, bucket, originUS)...)
	if len(markers) > maxAudioMarkers {
		markers = markers[:maxAudioMarkers]
	}
	return bpm, markers
}

func loudnessMarkers(peaks []int16, bucket float64, originUS int64) []AudioMarker {
	if bucket <= 0 || len(peaks) == 0 {
		return nil
	}
	step := int(math.Round(1 / bucket))
	if step < 1 {
		step = 1
	}
	var out []AudioMarker
	for i := 0; i < len(peaks); i += step {
		end := i + step
		if end > len(peaks) {
			end = len(peaks)
		}
		var sum float64
		for _, p := range peaks[i:end] {
			amp := float64(p) / 32767
			sum += amp * amp
		}
		rms := math.Sqrt(sum / float64(end-i))
		db := -70.0
		if rms > 1e-6 {
			db = 20 * math.Log10(rms)
		}
		out = append(out, AudioMarker{
			Kind:   MarkerLoudness,
			TimeUS: originUS + int64(math.Round(float64(i)*bucket*1e6)),
			Value:  math.Round(db*10) / 10,
		})
	}
	return out
}
