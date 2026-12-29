package mcp

import (
	"math"
	"strings"
	"unicode"

	"thirdcoast.systems/rewind/pkg/captions"
)

// alignTeaserToCue snaps a short's hook onto the transcript cue that says it.
// timestamp is the matched cue's Start. start/end are that cue's spoken beat
// after a short pad. matched is false when no cue in range fits the evidence.
func alignTeaserToCue(cues []captions.Cue, evidence string, proposedStart, proposedEnd float64) (timestamp, start, end float64, matched bool) {
	if len(cues) == 0 || strings.TrimSpace(evidence) == "" {
		return 0, 0, 0, false
	}
	if i, ok := bestCueMatch(cues, evidence, proposedStart, cuesOverlapping(cues, proposedStart-45, proposedEnd+45)); ok {
		if ts, start, end, matched := cueBeat(cues, i); matched && end > start {
			return ts, start, end, true
		}
	}
	if i, ok := bestCueMatch(cues, evidence, proposedStart, cuesOverlapping(cues, proposedStart, proposedEnd)); ok {
		if ts, start, end, matched := cueBeat(cues, i); matched && end > start {
			return ts, start, end, true
		}
	}
	return 0, 0, 0, false
}

func cuesOverlapping(cues []captions.Cue, lo, hi float64) []int {
	if hi < lo {
		lo, hi = hi, lo
	}
	out := make([]int, 0)
	for i, c := range cues {
		if c.End > lo && c.Start < hi {
			out = append(out, i)
		}
	}
	return out
}

func bestCueMatch(cues []captions.Cue, evidence string, proposedStart float64, indexes []int) (int, bool) {
	needle := normalizeCueMatchText(evidence)
	if needle == "" || len(indexes) == 0 {
		return 0, false
	}
	best := -1
	bestScore := -1.0
	bestDist := 0.0
	for _, i := range indexes {
		hay := normalizeCueMatchText(cues[i].Text)
		if hay == "" {
			continue
		}
		score := tokenJaccard(hay, needle)
		if !containsPhrase(needle, hay) && !containsPhrase(hay, needle) && score < 0.45 {
			continue
		}
		dist := math.Abs(cues[i].Start - proposedStart)
		if best < 0 || score > bestScore || (score == bestScore && dist < bestDist) {
			best = i
			bestScore = score
			bestDist = dist
		}
	}
	if best < 0 {
		return 0, false
	}
	return best, true
}

func cueBeat(cues []captions.Cue, index int) (float64, float64, float64, bool) {
	cue := cues[index]
	if math.IsNaN(cue.Start) || math.IsNaN(cue.End) || cue.End < cue.Start {
		return 0, 0, 0, false
	}
	timestamp := cue.Start
	start, end := cue.Start, cue.End
	if end-start < 0.4 {
		next := math.Inf(1)
		found := false
		for i, c := range cues {
			if i == index || !(c.Start > cue.Start) || c.Start >= next {
				continue
			}
			next = c.Start
			found = true
		}
		if found {
			end = next
		}
	}
	start -= 0.15
	end += 0.25
	if start < 0 {
		start = 0
	}
	if end-start > 25 {
		end = start + 25
	}
	if end <= start {
		end = start + 0.4
	}
	return timestamp, start, end, true
}

func normalizeCueMatchText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		switch r {
		case '\'', '\u2019', '\u2018':
			continue
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
			continue
		}
		b.WriteByte(' ')
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func containsPhrase(hay, needle string) bool {
	if hay == "" || needle == "" {
		return false
	}
	return strings.Contains(" "+hay+" ", " "+needle+" ")
}

func tokenJaccard(a, b string) float64 {
	as := strings.Fields(a)
	bs := strings.Fields(b)
	if len(as) == 0 || len(bs) == 0 {
		return 0
	}
	setA := make(map[string]struct{}, len(as))
	for _, t := range as {
		setA[t] = struct{}{}
	}
	setB := make(map[string]struct{}, len(bs))
	inter := 0
	for _, t := range bs {
		if _, seen := setB[t]; seen {
			continue
		}
		setB[t] = struct{}{}
		if _, ok := setA[t]; ok {
			inter++
		}
	}
	union := len(setA) + len(setB) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}
