package showseg

import (
	"strings"

	"thirdcoast.systems/rewind/pkg/captions"
)

const openingMusicCapSeconds = 15 * 60

// RangeLabel is a merged content type over cue bounds.
type RangeLabel struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Kind  string  `json:"kind"`
}

// SoundSpan is one detector event. Kind music extends an opening intro.
type SoundSpan struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Kind  string  `json:"kind"`
}

// LabelRanges merges cues into talk, music, lyrics, credits, or ad_read.
// A music event makes the overlapping cue music, or lyrics when the line is verse-like.
func LabelRanges(cues []captions.Cue, sounds []SoundSpan) []RangeLabel {
	out := make([]RangeLabel, 0)
	for _, cue := range cues {
		if cue.End <= cue.Start {
			continue
		}
		kind := labelCue(cue, sounds)
		if len(out) > 0 && out[len(out)-1].Kind == kind && cue.Start <= out[len(out)-1].End+0.05 {
			out[len(out)-1].End = cue.End
			continue
		}
		out = append(out, RangeLabel{Start: cue.Start, End: cue.End, Kind: kind})
	}
	return out
}

// ApplyLabels drops ad-read-only pieces and extends one opening music intro.
// The music end is capped at 15 minutes. A missing sound list leaves Detect unchanged
// except for ad-read text.
func ApplyLabels(result Result, cues []captions.Cue, sounds []SoundSpan) Result {
	labels := LabelRanges(cues, sounds)
	kept := make([]Segment, 0, len(result.Segments))
	for _, seg := range result.Segments {
		if coversOnlyAd(seg, cues) {
			continue
		}
		kept = append(kept, seg)
	}
	result.Segments = kept
	adEnd := leadingAdEnd(labels)
	result = extendOpeningMusic(result, sounds)
	cut := adEnd
	if result.IntroExcluded && result.IntroEnd > cut {
		cut = result.IntroEnd
	}
	if cut > 0 {
		result.Segments = trimSegmentsTo(result.Segments, cues, cut)
	}
	return indexSegments(result)
}

func labelCue(cue captions.Cue, sounds []SoundSpan) string {
	if isAdRead(cue.Text) {
		return "ad_read"
	}
	if isCredits(cue.Text) {
		return "credits"
	}
	if overlapsKind(cue.Start, cue.End, sounds, "music") {
		if verseLike(cue.Text) {
			return "lyrics"
		}
		return "music"
	}
	return "talk"
}

func isAdRead(text string) bool {
	n := normalizeCue(text)
	if n == "" {
		return false
	}
	if strings.Contains(n, "prizepicks") || strings.Contains(n, "sponsor") || strings.Contains(n, "use code") {
		return true
	}
	return hasWord(n, "lucy")
}

func isCredits(text string) bool {
	n := normalizeCue(text)
	return strings.Contains(n, "credits") || strings.Contains(n, "thanks for watching") || strings.Contains(n, "follow me")
}

func verseLike(text string) bool {
	trimmed := strings.TrimSpace(text)
	if strings.Count(trimmed, "\n") > 0 {
		return true
	}
	return strings.Contains(trimmed, "♪") && !isMusicMarker(trimmed)
}

func hasWord(norm, word string) bool {
	if norm == word {
		return true
	}
	return strings.Contains(norm, " "+word+" ") || strings.HasPrefix(norm, word+" ") || strings.HasSuffix(norm, " "+word)
}

func overlapsKind(start, end float64, sounds []SoundSpan, kind string) bool {
	for _, sound := range sounds {
		if !strings.EqualFold(sound.Kind, kind) || sound.End <= sound.Start {
			continue
		}
		if sound.End > start && sound.Start < end {
			return true
		}
	}
	return false
}

func coversOnlyAd(seg Segment, cues []captions.Cue) bool {
	n := 0
	for _, cue := range cues {
		if cue.End <= seg.Start || cue.Start >= seg.End {
			continue
		}
		n++
		if !isAdRead(cue.Text) {
			return false
		}
	}
	return n > 0
}

func leadingAdEnd(labels []RangeLabel) float64 {
	end := 0.0
	for _, label := range labels {
		if label.Kind != "ad_read" || label.Start > end+0.5 {
			break
		}
		end = label.End
	}
	return end
}

func extendOpeningMusic(result Result, sounds []SoundSpan) Result {
	end := 0.0
	started := false
	for progressed := true; progressed; {
		progressed = false
		for _, sound := range sounds {
			if !strings.EqualFold(sound.Kind, "music") || sound.End <= sound.Start {
				continue
			}
			if !started {
				if sound.Start > 1 {
					continue
				}
				end = sound.End
				started = true
				progressed = true
				continue
			}
			if sound.Start <= end+0.5 && sound.End > end {
				end = sound.End
				progressed = true
			}
		}
		if end >= openingMusicCapSeconds {
			end = openingMusicCapSeconds
			break
		}
	}
	if !started || end < result.IntroEnd || (end == result.IntroEnd && result.IntroExcluded && result.IntroStart == 0) {
		return result
	}
	result.IntroExcluded = true
	result.IntroStart = 0
	if end > result.IntroEnd {
		result.IntroEnd = end
	}
	return result
}

func trimSegmentsTo(segments []Segment, cues []captions.Cue, cut float64) []Segment {
	out := make([]Segment, 0, len(segments))
	for _, seg := range segments {
		if seg.End <= cut {
			continue
		}
		if seg.Start < cut {
			if start, ok := firstCueAtOrAfter(cues, cut); ok {
				seg.Start = start
			} else {
				seg.Start = cut
			}
			if seg.End <= seg.Start {
				continue
			}
		}
		out = append(out, seg)
	}
	return out
}

func firstCueAtOrAfter(cues []captions.Cue, t float64) (float64, bool) {
	rest := cuesAtOrAfter(cues, t)
	if len(rest) == 0 {
		return 0, false
	}
	return rest[0].Start, true
}

// SpanKind reports ad_read when the title or summary is a sponsor read, or when
// ad_read labels cover at least 80 percent of [start, end]. Otherwise it is talk.
func SpanKind(title, summary string, start, end float64, labels []RangeLabel) string {
	if isAdRead(title) || isAdRead(summary) {
		return "ad_read"
	}
	if end > start && adCoverage(start, end, labels)/(end-start) >= 0.8 {
		return "ad_read"
	}
	return "talk"
}

// TrimAdRead keeps the longest piece of [start, end] outside ad_read labels.
// A span with no ad overlap is kept as submitted. After an overlap, a longest
// remaining piece under 0.2 seconds is dropped.
func TrimAdRead(start, end float64, labels []RangeLabel) (float64, float64, bool) {
	if end <= start {
		return start, end, false
	}
	free := [][2]float64{{start, end}}
	touched := false
	for _, label := range labels {
		if label.Kind != "ad_read" || label.End <= label.Start {
			continue
		}
		next := make([][2]float64, 0, len(free))
		for _, piece := range free {
			if label.End <= piece[0] || label.Start >= piece[1] {
				next = append(next, piece)
				continue
			}
			touched = true
			if label.Start > piece[0] {
				next = append(next, [2]float64{piece[0], label.Start})
			}
			if label.End < piece[1] {
				next = append(next, [2]float64{label.End, piece[1]})
			}
		}
		free = next
	}
	if !touched {
		return start, end, true
	}
	bestA, bestB, bestLen := 0.0, 0.0, 0.0
	for _, piece := range free {
		if d := piece[1] - piece[0]; d > bestLen {
			bestA, bestB, bestLen = piece[0], piece[1], d
		}
	}
	if bestLen < 0.2 {
		return start, end, false
	}
	return bestA, bestB, true
}

func adCoverage(start, end float64, labels []RangeLabel) float64 {
	covered := 0.0
	for _, label := range labels {
		if label.Kind != "ad_read" || label.End <= label.Start {
			continue
		}
		a := start
		if label.Start > a {
			a = label.Start
		}
		b := end
		if label.End < b {
			b = label.End
		}
		if b > a {
			covered += b - a
		}
	}
	span := end - start
	if covered > span {
		return span
	}
	return covered
}
