package clipcoverage

import (
	"cmp"
	"math"
	"slices"
	"sort"
	"strings"

	"thirdcoast.systems/rewind/internal/db"
)

type Moment struct {
	VideoID  string   `json:"video_id"`
	Title    string   `json:"title"`
	Start    float64  `json:"start"`
	End      float64  `json:"end"`
	Duration float64  `json:"duration"`
	Summary  string   `json:"summary"`
	Score    float64  `json:"score"`
	Signals  []string `json:"signals"`
}

type Search struct {
	Format, Topic              string
	IncludeCovered, IncludeAds bool
}

func oneLine(s string) string {
	text := strings.Join(strings.Fields(s), " ")
	if r := []rune(text); len(r) > 180 {
		return string(r[:179]) + "…"
	}
	return text
}

func Rank(ms []Moment, limit int) []Moment {
	slices.SortStableFunc(ms, func(a, b Moment) int { return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Start, b.Start)) })
	out := make([]Moment, 0, limit)
next:
	for _, m := range ms {
		for _, x := range out {
			if x.VideoID == m.VideoID && min(x.End, m.End)-max(x.Start, m.Start) > 0.5*min(m.Duration, x.Duration) {
				continue next
			}
		}
		out = append(out, m)
		if len(out) == limit {
			break
		}
	}
	return out
}

// Moments builds every candidate inside a single gap. A partial window must
// earn a topic match from its own cues, never from text in the removed part.
func (e *Episode) Moments(s Search, peaks []int16, bucket float64) []Moment {
	var out []Moment
	baseline := 0.0
	for _, v := range peaks {
		baseline += math.Abs(float64(v))
	}
	baseline /= float64(max(1, len(peaks)))
	topic := strings.ToLower(strings.Join(strings.Fields(s.Topic), " "))
	long := s.Format == "long"
	minimum := 10.0
	if long {
		minimum = 180
	}
	add := func(a, b float64, w *db.CoverageWindowsRow, shift bool) {
		if b <= a || (topic == "" && b-a < minimum) {
			return
		}
		m := Moment{VideoID: e.VideoID, Title: e.Title, Start: a, End: b, Duration: b - a, Signals: []string{}}
		hit := topic == ""
		if w != nil && a <= w.StartTs && b >= w.EndTs {
			m.Summary = oneLine(cmp.Or(w.Title, w.Hook, w.Summary))
			hit = hit || strings.Contains(strings.ToLower(strings.Join([]string{w.Title, w.Summary, w.Hook, strings.Join(w.Topics, " ")}, " ")), topic)
			m.Score += 1
			m.Signals = append(m.Signals, "context")
			if shift {
				m.Score += 2
				m.Signals = append(m.Signals, "topic_shift")
			}
		}
		i := sort.Search(len(e.cues), func(i int) bool { return e.cues[i].Start >= a })
		var text strings.Builder
		for _, c := range e.cues[i:] {
			if c.Start >= b {
				break
			}
			if c.End > b {
				continue
			}
			if m.Summary == "" {
				m.Summary = oneLine(c.Text)
			}
			if topic != "" {
				text.WriteString(c.Text)
				text.WriteByte(' ')
			}
			if strings.Contains(strings.ToLower(c.Text), "[laughter]") && !slices.Contains(m.Signals, "laughter") {
				m.Signals = append(m.Signals, "laughter")
				m.Score += 3
			}
		}
		if topic != "" && strings.Contains(strings.ToLower(strings.Join(strings.Fields(text.String()), " ")), topic) {
			hit = true
			// Show the matching line, not the unrelated lead-in of the excerpt.
			for _, cue := range e.cues[i:] {
				if cue.Start >= b {
					break
				}
				if cue.End <= b && strings.Contains(strings.ToLower(cue.Text), topic) {
					m.Summary = oneLine(cue.Text)
					break
				}
			}
			m.Score += 3
			m.Signals = append(m.Signals, "topic_in_transcript")
		}
		if !hit || m.Summary == "" {
			return
		}
		i = sort.Search(len(e.events), func(i int) bool { return e.events[i].StartTs >= a })
		for _, event := range e.events[i:] {
			if event.StartTs >= b {
				break
			}
			if event.StartTs < a || event.EndTs > b || slices.Contains(m.Signals, event.Kind) {
				continue
			}
			m.Signals = append(m.Signals, event.Kind)
			m.Score += 2 + min(1, max(0, event.ScorePeak))
		}
		last, changes, lastEnd := "", 0, 0.0
		i = sort.Search(len(e.turns), func(i int) bool { return e.turns[i].Start >= a })
		for _, t := range e.turns[i:] {
			if t.Start >= b {
				break
			}
			if t.Pooled || t.Speaker == "" || t.End > b {
				continue
			}
			if last != "" && last != t.Speaker && t.Start-lastEnd <= 3 {
				changes++
			}
			last, lastEnd = t.Speaker, t.End
		}
		if changes >= 2 {
			m.Score += min(3, float64(changes)*30/m.Duration)
			m.Signals = append(m.Signals, "back_and_forth")
		}
		if bucket > 0 && baseline > 0 && !slices.Contains(m.Signals, "volume_spike") {
			lo, hi := int(math.Ceil(a/bucket)), min(len(peaks), int(b/bucket))
			for j := lo; j < hi; j++ {
				if math.Abs(float64(peaks[j])) >= 2*baseline {
					m.Score += 1
					m.Signals = append(m.Signals, "volume_spike")
					break
				}
			}
		}
		m.Score = math.Round(m.Score*100) / 100
		out = append(out, m)
	}
	for _, g := range e.gaps(!s.IncludeCovered, !s.IncludeAds) {
		if topic == "" && g[1]-g[0] < minimum {
			continue
		}
		prev := ""
		for _, w := range e.windows {
			if topic == "" && ((w.Kind == "short") == long) {
				continue
			}
			key := strings.ToLower(cmp.Or(strings.Join(w.Topics, " "), w.Title))
			shift := prev != "" && key != "" && key != prev
			prev = key
			a, b := max(g[0], w.StartTs), min(g[1], w.EndTs)
			if topic == "" && !long && b-a > 180 {
				continue
			}
			add(a, b, w, shift)
		}
		// With sparse or missing analysis, use complete transcript cues as
		// boundaries. Expose long runs whole instead of slicing by a time cap.
		i := sort.Search(len(e.cues), func(i int) bool { return e.cues[i].Start >= g[0] })
		for i < len(e.cues) && e.cues[i].Start < g[1] {
			a, b := e.cues[i].Start, e.cues[i].Start
			for i < len(e.cues) && e.cues[i].Start < g[1] {
				c := e.cues[i]
				if b > a && (c.Start-b > 15 || (!long && c.End-a > 60)) {
					break
				}
				i++
				if c.End <= g[1] && (long || c.End-a <= 180) {
					b = c.End
				}
			}
			add(a, b, nil, false)
		}
	}
	return out
}
