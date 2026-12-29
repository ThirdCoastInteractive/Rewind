package censor

import (
	"encoding/json"
	"math"
)

// ClipCueJSON returns the cue JSON that overlaps windows.
// windows holds source ranges in seconds. An empty list returns raw unchanged.
// A cue with an unreadable start or end is kept. When a cue's end is before
// its start, the cue is treated as a point at start.
// Null and empty input return nil.
func ClipCueJSON(raw []byte, windows [][2]float64) ([]byte, error) {
	raw = bytesTrim(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	cues, err := decodeCueMessages(raw)
	if err != nil {
		return nil, err
	}
	if len(cues) == 0 {
		return nil, nil
	}
	if len(windows) == 0 {
		return raw, nil
	}
	kept := make([]json.RawMessage, 0, len(cues))
	for _, cue := range cues {
		if cueOverlapsAny(cue, windows) {
			kept = append(kept, cue)
		}
	}
	if len(kept) == 0 {
		return nil, nil
	}
	if len(kept) == len(cues) {
		return raw, nil
	}
	return json.Marshal(kept)
}

func decodeCueMessages(raw []byte) ([]json.RawMessage, error) {
	var cues []json.RawMessage
	if err := json.Unmarshal(raw, &cues); err == nil {
		return cues, nil
	} else {
		arrayErr := err
		var wrap struct {
			Cues []json.RawMessage `json:"cues"`
		}
		if err := json.Unmarshal(raw, &wrap); err != nil {
			return nil, arrayErr
		}
		return wrap.Cues, nil
	}
}

func cueOverlapsAny(raw json.RawMessage, windows [][2]float64) bool {
	var head struct {
		Start json.RawMessage `json:"start"`
		End   json.RawMessage `json:"end"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return true
	}
	start, okStart := parseCueTime(head.Start)
	end, okEnd := parseCueTime(head.End)
	if !okStart || !okEnd {
		return true
	}
	if end < start {
		end = start
	}
	for _, window := range windows {
		if end > window[0] && start < window[1] {
			return true
		}
	}
	return false
}

func parseCueTime(raw json.RawMessage) (float64, bool) {
	raw = bytesTrim(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var n float64
	if err := json.Unmarshal(raw, &n); err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n, true
}
