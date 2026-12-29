package analysistimeline

import (
	"sort"
	"strings"
	"unicode"

	"thirdcoast.systems/rewind/pkg/captions"
)

// SpeechSpan is a consecutive group of timed words from a single cue.
// An empty Speaker means that the turn evidence did not identify one voice.
type SpeechSpan struct {
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Text    string  `json:"text"`
	Speaker string  `json:"speaker,omitempty"`
}

// SpeakerIndex finds overlapping turns without rescanning a recording for
// every word. Prefix maxima also find long turns nested around shorter ones.
type SpeakerIndex struct {
	turns []Turn
	ends  []float64
}

func NewSpeakerIndex(turns []Turn) SpeakerIndex {
	var s SpeakerIndex
	for _, t := range turns {
		t.Speaker = strings.TrimSpace(t.Speaker)
		if t.Speaker != "" && UsableInterval(t.Start, t.End) {
			s.turns = append(s.turns, t)
		}
	}
	sort.Slice(s.turns, func(i, j int) bool { return s.turns[i].Start < s.turns[j].Start })
	var end float64
	for _, t := range s.turns {
		end = max(end, t.End)
		s.ends = append(s.ends, end)
	}
	return s
}

// voice requires one speaker covering at least half the interval. Overlapping
// detections of that person count only once. Never resolve competing labels by
// turn order or the midpoint of a caption.
func (s SpeakerIndex) voice(start, end float64) (string, []string) {
	if !UsableInterval(start, end) {
		return "", nil
	}
	i := sort.Search(len(s.ends), func(i int) bool { return s.ends[i] > start })
	labels := map[string]bool{}
	var names []string
	uncertain := false
	last, covered := start, 0.0
	for _, t := range s.turns[i:] {
		if t.Start >= end {
			break
		}
		if t.End <= start {
			continue
		}
		if t.Pooled {
			// This track represents several unrelated voices. It rules
			// out a sole speaker, but cannot supply a name of its own.
			uncertain = true
			continue
		}
		if !labels[t.Speaker] {
			labels[t.Speaker] = true
			names = append(names, t.Speaker)
		}
		if t.End > last {
			next := min(t.End, end)
			covered += next - max(last, t.Start)
			last = next
		}
	}
	sort.Strings(names)
	if !uncertain && len(names) == 1 && covered*2 >= end-start {
		return names[0], names
	}
	return "", names
}

// Activity returns the exact intersections with a caption. No transcript words
// are inferred from these intervals, which may cover only part of the cue.
func (s SpeakerIndex) Activity(start, end float64) []Turn {
	var active []Turn
	i := sort.Search(len(s.ends), func(i int) bool { return s.ends[i] > start })
	for _, t := range s.turns[i:] {
		if t.Start >= end {
			break
		}
		if t.Pooled || t.End <= start {
			continue
		}
		active = append(active, Turn{Start: max(t.Start, start), End: min(t.End, end), Speaker: t.Speaker})
	}
	return active
}

// Concurrent keeps independent reads separate from the original transcript.
func (s SpeakerIndex) Concurrent(start, end float64) []SpeechSpan {
	var spans []SpeechSpan
	i := sort.Search(len(s.ends), func(i int) bool { return s.ends[i] > start })
	for _, t := range s.turns[i:] {
		if t.Start >= end {
			break
		}
		var parts []string
		for _, w := range t.Separated {
			if start <= w.At && w.At < end {
				parts = append(parts, w.Text)
			}
		}
		if len(parts) > 0 {
			spans = append(spans, SpeechSpan{Start: max(t.Start, start), End: min(t.End, end), Text: strings.Join(parts, " "), Speaker: t.Speaker})
		}
	}
	return spans
}

func token(s string) string {
	return strings.ToLower(strings.TrimFunc(s, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) }))
}

// Resolve only a unique on-time token in a complete named group.
func (s SpeakerIndex) separatedWord(start, end float64, text string) string {
	text = token(text)
	if text == "" {
		return ""
	}
	winner := ""
	streams := 0
	i := sort.Search(len(s.ends), func(i int) bool { return s.ends[i] > start })
	for _, t := range s.turns[i:] {
		if t.Start >= end {
			break
		}
		if t.End <= start {
			continue
		}
		if t.Start > start || t.End < end || len(t.Separated) == 0 || t.Pooled {
			return ""
		}
		streams++
		for _, w := range t.Separated {
			if w.At >= start-.16 && w.At <= start+.20 && token(w.Text) == text {
				if winner != "" {
					return ""
				}
				winner = t.Speaker
			}
		}
	}
	if streams == 2 || streams == 3 {
		return winner
	}
	return ""
}

// Attribute keeps the original text and caption boundaries. Only split a line
// when ordered word times account for the whole text, including punctuation.
func (s SpeakerIndex) Attribute(c captions.Cue) Cue {
	out := Cue{Start: c.Start, End: c.End, Text: c.Text}
	out.Speaker, out.Speakers = s.voice(c.Start, c.End)
	if len(out.Speakers) == 0 || len(c.Words) == 0 {
		return out
	}
	var spans []SpeechSpan
	remaining := strings.TrimSpace(c.Text)
	prev := c.Start
	startOfSpan := remaining
	for _, w := range c.Words {
		text := strings.TrimSpace(w.Text)
		if text == "" || !strings.HasPrefix(remaining, text) || !UsableInterval(w.Start, w.End) ||
			w.Start < prev || w.End > c.End {
			return out
		}
		previous := remaining
		remaining = strings.TrimSpace(remaining[len(text):])
		prev = w.End
		label, competing := s.voice(w.Start, w.End)
		if label == "" && (len(competing) == 2 || len(competing) == 3) {
			label = s.separatedWord(w.Start, w.End, text)
		}
		if n := len(spans); n > 0 && spans[n-1].Speaker == label {
			spans[n-1].End = w.End
			spans[n-1].Text = strings.TrimSpace(startOfSpan[:len(startOfSpan)-len(remaining)])
		} else {
			startOfSpan = previous
			spans = append(spans, SpeechSpan{Start: w.Start, End: w.End, Speaker: label, Text: text})
		}
	}
	if remaining != "" {
		return out
	}
	out.Speaker = ""
	if len(spans) == 1 {
		out.Speaker = spans[0].Speaker
	} else {
		out.Spans = spans
	}
	return out
}

// SpeechText is prompt text only. Speaker evidence never changes cue IDs,
// stored dialogue or the plain text used for transcript search.
func SpeechText(text string, spans []SpeechSpan) string {
	if len(spans) == 0 {
		return text
	}
	var parts []string
	for _, span := range spans {
		name := span.Speaker
		if name == "" {
			name = "uncertain"
		}
		parts = append(parts, "["+name+"] "+span.Text)
	}
	return strings.Join(parts, " ")
}
