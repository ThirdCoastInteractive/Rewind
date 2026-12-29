package stitch

import (
	"math"
	"sort"
	"strings"
)

// SpeakerTurn is one diarized interval on the source clock, in seconds.
type SpeakerTurn struct {
	Start   float64
	End     float64
	Speaker string
}

// CueLine is one transcript cue before a speaker is chosen.
type CueLine struct {
	Start float64
	End   float64
	Text  string
}

// CueSpeakers is a transcript cue with exactly one primary speaker.
// AlsoSpeaking is every other speaker that overlaps the cue.
type CueSpeakers struct {
	Start          float64  `json:"start"`
	End            float64  `json:"end"`
	Text           string   `json:"text,omitempty"`
	PrimarySpeaker string   `json:"primary_speaker"`
	AlsoSpeaking   []string `json:"also_speaking"`
}

// SpokenSpan is who spoke during one interval.
// Speaker is the diarization label. PersonID is set when that label's tag has one.
type SpokenSpan struct {
	PersonID string  `json:"person_id,omitempty"`
	Speaker  string  `json:"speaker"`
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	Overlap  bool    `json:"overlap"`
}

type speakerOverlap struct {
	overlap float64
	first   float64
}

// PrimarySpeakers picks one primary speaker per cue: the speaker with the most
// overlap. Other overlapping speakers are also_speaking. A tie goes to the
// speaker whose overlapping turn starts earliest, then the label.
func PrimarySpeakers(cues []CueLine, turns []SpeakerTurn) []CueSpeakers {
	out := make([]CueSpeakers, 0, len(cues))
	for _, cue := range cues {
		by := map[string]speakerOverlap{}
		if validSpan(cue.Start, cue.End) {
			for _, turn := range turns {
				speaker := strings.TrimSpace(turn.Speaker)
				if speaker == "" || !validSpan(turn.Start, turn.End) {
					continue
				}
				sec := overlapLen(cue.Start, cue.End, turn.Start, turn.End)
				if sec <= 0 {
					continue
				}
				row, ok := by[speaker]
				if !ok || turn.Start < row.first {
					row.first = turn.Start
				}
				row.overlap += sec
				by[speaker] = row
			}
		}
		primary := ""
		var best speakerOverlap
		names := make([]string, 0, len(by))
		for name, row := range by {
			names = append(names, name)
			if primary == "" || morePrimary(name, row, primary, best) {
				primary = name
				best = row
			}
		}
		also := make([]string, 0)
		for _, name := range names {
			if name != primary {
				also = append(also, name)
			}
		}
		sort.Strings(also)
		out = append(out, CueSpeakers{
			Start: cue.Start, End: cue.End, Text: cue.Text,
			PrimarySpeaker: primary, AlsoSpeaking: also,
		})
	}
	return out
}

// morePrimary reports that candidate beats the current primary.
// More overlap wins. Equal overlap goes to the earlier turn, then the label.
func morePrimary(name string, row speakerOverlap, primary string, best speakerOverlap) bool {
	if row.overlap > best.overlap+1e-9 {
		return true
	}
	if math.Abs(row.overlap-best.overlap) > 1e-9 {
		return false
	}
	if row.first < best.first-1e-9 {
		return true
	}
	if math.Abs(row.first-best.first) > 1e-9 {
		return false
	}
	return name < primary
}

// SplitBySpeaker returns who spoke between start and end.
// A person id replaces nothing: it is set only when people has one for that label.
// A range with no turns returns an empty list. Overlapping speakers are kept and flagged.
func SplitBySpeaker(turns []SpeakerTurn, people map[string]string, start, end float64) []SpokenSpan {
	if !validSpan(start, end) {
		return []SpokenSpan{}
	}
	type span struct {
		speaker    string
		start, end float64
	}
	raw := make([]span, 0, len(turns))
	for _, turn := range turns {
		speaker := strings.TrimSpace(turn.Speaker)
		if speaker == "" || !validSpan(turn.Start, turn.End) {
			continue
		}
		lo, hi := turn.Start, turn.End
		if start > lo {
			lo = start
		}
		if end < hi {
			hi = end
		}
		if hi <= lo {
			continue
		}
		raw = append(raw, span{speaker: speaker, start: lo, end: hi})
	}
	if len(raw) == 0 {
		return []SpokenSpan{}
	}
	sort.Slice(raw, func(i, j int) bool {
		if raw[i].speaker != raw[j].speaker {
			return raw[i].speaker < raw[j].speaker
		}
		if raw[i].start != raw[j].start {
			return raw[i].start < raw[j].start
		}
		return raw[i].end < raw[j].end
	})
	merged := make([]span, 0, len(raw))
	for _, item := range raw {
		if n := len(merged); n > 0 && merged[n-1].speaker == item.speaker && item.start <= merged[n-1].end {
			if item.end > merged[n-1].end {
				merged[n-1].end = item.end
			}
			continue
		}
		merged = append(merged, item)
	}
	out := make([]SpokenSpan, 0, len(merged))
	for i, item := range merged {
		overlap := false
		for j, other := range merged {
			if i == j || other.speaker == item.speaker {
				continue
			}
			if other.start < item.end && other.end > item.start {
				overlap = true
				break
			}
		}
		row := SpokenSpan{Speaker: item.speaker, Start: item.start, End: item.end, Overlap: overlap}
		if people != nil {
			if id := strings.TrimSpace(people[item.speaker]); id != "" {
				row.PersonID = id
			}
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		if out[i].End != out[j].End {
			return out[i].End < out[j].End
		}
		if out[i].Speaker != out[j].Speaker {
			return out[i].Speaker < out[j].Speaker
		}
		return out[i].PersonID < out[j].PersonID
	})
	return out
}

func validSpan(start, end float64) bool {
	return !math.IsNaN(start) && !math.IsNaN(end) && !math.IsInf(start, 0) && !math.IsInf(end, 0) && end > start
}

func overlapLen(a0, a1, b0, b1 float64) float64 {
	lo := a0
	if b0 > lo {
		lo = b0
	}
	hi := a1
	if b1 < hi {
		hi = b1
	}
	if hi <= lo {
		return 0
	}
	return hi - lo
}
