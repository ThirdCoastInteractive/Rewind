package analysistimeline

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
)

// FormatVersion identifies the canonical serialized timeline shape.
const FormatVersion = "analysis-timeline-v1"

// Cue is a stored transcript cue, with speaker labels from overlapping turns.
type Cue struct {
	ID       int          `json:"id"`
	Start    float64      `json:"start"`
	End      float64      `json:"end"`
	Text     string       `json:"text"`
	Speaker  string       `json:"speaker,omitempty"`
	Speakers []string     `json:"speakers,omitempty"`
	Spans    []SpeechSpan `json:"speech_spans,omitempty"`
}

type SeparatedWord struct {
	At   float64 `json:"at"`
	Text string  `json:"text"`
}

// Turn is one diarized speaker-active interval.
type Turn struct {
	Start     float64         `json:"start"`
	End       float64         `json:"end"`
	Speaker   string          `json:"speaker"`
	Pooled    bool            `json:"pooled,omitempty"`
	Separated []SeparatedWord `json:"separated,omitempty"`
}

// Event is one audio event row from a successful event set.
type Event struct {
	Start     float64 `json:"start"`
	End       float64 `json:"end"`
	Kind      string  `json:"kind"`
	ScorePeak float64 `json:"score_peak"`
	ScoreMean float64 `json:"score_mean"`
}

// Picture is one indexed-frame change, or a single stable row when frames barely move.
type Picture struct {
	At    float64 `json:"at"`
	Kind  string  `json:"kind"` // "change" or "stable"
	Score float64 `json:"score"`
}

// Timeline holds the evidence inputs used by analysis jobs.
type Timeline struct {
	Cues         []Cue     `json:"cues"`
	Turns        []Turn    `json:"turns"`
	Events       []Event   `json:"events"`
	Pictures     []Picture `json:"pictures"`
	VisualSource string    `json:"visual_source,omitempty"`
	VisualModel  string    `json:"visual_model,omitempty"`
	Fingerprint  string    `json:"fingerprint"`
}

// UsableInterval reports a finite range with a positive length.
func UsableInterval(start, end float64) bool {
	if math.IsNaN(start) || math.IsNaN(end) || math.IsInf(start, 0) || math.IsInf(end, 0) {
		return false
	}
	return start >= 0 && end > start
}

// Validate rejects invalid or non-finite time ranges before evidence is hashed or rendered.
func Validate(t *Timeline) error {
	if t == nil {
		return fmt.Errorf("nil analysis timeline")
	}
	for _, c := range t.Cues {
		if math.IsNaN(c.Start) || math.IsNaN(c.End) || math.IsInf(c.Start, 0) || math.IsInf(c.End, 0) || c.Start < 0 || c.End <= c.Start {
			return fmt.Errorf("invalid cue interval %d", c.ID)
		}
	}
	for _, x := range t.Turns {
		if math.IsNaN(x.Start) || math.IsNaN(x.End) || math.IsInf(x.Start, 0) || math.IsInf(x.End, 0) || x.Start < 0 || x.End <= x.Start {
			return fmt.Errorf("invalid speaker interval")
		}
	}
	for _, e := range t.Events {
		if math.IsNaN(e.Start) || math.IsNaN(e.End) || math.IsInf(e.Start, 0) || math.IsInf(e.End, 0) || e.Start < 0 || e.End <= e.Start {
			return fmt.Errorf("invalid audio event interval")
		}
	}
	for _, p := range t.Pictures {
		if p.Kind != "change" && p.Kind != "stable" {
			return fmt.Errorf("invalid picture kind")
		}
		if math.IsNaN(p.At) || math.IsInf(p.At, 0) || p.At < 0 {
			return fmt.Errorf("invalid picture time")
		}
		if math.IsNaN(p.Score) || math.IsInf(p.Score, 0) || p.Score < 0 {
			return fmt.Errorf("invalid picture score")
		}
	}
	return nil
}

// AttributeSpeakers preserves the candidate labels but only attributes a
// complete untimed line to a single sufficiently covered voice.
func AttributeSpeakers(cues []Cue, turns []Turn) []Cue {
	out := append([]Cue(nil), cues...)
	index := NewSpeakerIndex(turns)
	for i := range out {
		out[i].Speaker, out[i].Speakers = index.voice(out[i].Start, out[i].End)
		out[i].Spans = nil
	}
	return out
}

// PictureChanges marks sharp local jumps between consecutive visual samples.
// times and distances are parallel. distances[0] is unused (pass a negative).
// distances[i] is the cosine distance between sample i-1 and sample i.
func PictureChanges(times []float64, distances []float64) []Picture {
	n := len(times)
	if len(distances) < n {
		n = len(distances)
	}
	if n == 0 {
		return nil
	}
	changes := make([]Picture, 0)
	for i := 1; i <= n-2; i++ {
		d := distances[i]
		left, right := distances[i-1], distances[i+1]
		larger := left
		if right > larger {
			larger = right
		}
		if d >= 0.45 && d > left && d > right && d >= larger+0.05 {
			changes = append(changes, Picture{At: times[i], Kind: "change", Score: d})
		}
	}
	if len(changes) > 24 {
		sort.Slice(changes, func(i, j int) bool {
			if changes[i].Score != changes[j].Score {
				return changes[i].Score > changes[j].Score
			}
			if changes[i].At != changes[j].At {
				return changes[i].At < changes[j].At
			}
			return changes[i].Kind < changes[j].Kind
		})
		changes = changes[:24]
		sort.Slice(changes, func(i, j int) bool {
			if changes[i].At != changes[j].At {
				return changes[i].At < changes[j].At
			}
			if changes[i].Kind != changes[j].Kind {
				return changes[i].Kind < changes[j].Kind
			}
			return changes[i].Score < changes[j].Score
		})
	}
	if len(changes) > 0 {
		return changes
	}
	if len(times) == 0 {
		return nil
	}
	maxD := -1.0
	for i := 0; i < n; i++ {
		if distances[i] < 0 {
			continue
		}
		if distances[i] > maxD {
			maxD = distances[i]
		}
	}
	if maxD >= 0 && maxD < 0.20 {
		return []Picture{{At: times[0], Kind: "stable", Score: maxD}}
	}
	return nil
}

// CanonicalFingerprint hashes every available source and its explicit missing state.
func CanonicalFingerprint(transcriptHash, mediaFingerprint, turnSource, turnHash, eventSetID, eventDigest string, cues []Cue, turns []Turn, events []Event, visualSource, visualSetID, visualModel string, pictures []Picture) string {
	ts := append([]Turn(nil), turns...)
	sort.SliceStable(ts, func(i, j int) bool {
		if ts[i].Start == ts[j].Start {
			if ts[i].End == ts[j].End {
				return ts[i].Speaker < ts[j].Speaker
			}
			return ts[i].End < ts[j].End
		}
		return ts[i].Start < ts[j].Start
	})
	es := append([]Event(nil), events...)
	sort.SliceStable(es, func(i, j int) bool {
		if es[i].Start == es[j].Start {
			if es[i].End == es[j].End {
				return es[i].Kind < es[j].Kind
			}
			return es[i].End < es[j].End
		}
		return es[i].Start < es[j].Start
	})
	ps := append([]Picture(nil), pictures...)
	sort.Slice(ps, func(i, j int) bool {
		if ps[i].At != ps[j].At {
			return ps[i].At < ps[j].At
		}
		if ps[i].Kind != ps[j].Kind {
			return ps[i].Kind < ps[j].Kind
		}
		return ps[i].Score < ps[j].Score
	})
	p := struct {
		Format       string    `json:"format"`
		Config       string    `json:"config"`
		Transcript   string    `json:"transcript"`
		Media        string    `json:"media"`
		TurnSource   string    `json:"turn_source"`
		TurnHash     string    `json:"turn_hash"`
		EventSet     string    `json:"event_set"`
		EventDigest  string    `json:"event_digest"`
		VisualSource string    `json:"visual_source"`
		VisualSet    string    `json:"visual_set"`
		VisualModel  string    `json:"visual_model"`
		Cues         []Cue     `json:"cues"`
		Turns        []Turn    `json:"turns"`
		Events       []Event   `json:"events"`
		Pictures     []Picture `json:"pictures"`
	}{FormatVersion, "context-v6-timeline|analysis-input-v1", transcriptHash, mediaFingerprint, turnSource, turnHash, eventSetID, eventDigest, visualSource, visualSetID, visualModel, cues, ts, es, ps}
	b, err := json.Marshal(p)
	if err != nil {
		b = []byte("invalid:" + err.Error())
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
