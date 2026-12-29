// Package showseg splits a show into a cold open and chapters from transcript
// cues alone. Bounds are cue edges. At most one leading intro package is
// excluded. No timestamps are invented past the last cue.
package showseg

import (
	"strings"
	"unicode"

	"thirdcoast.systems/rewind/pkg/captions"
)

const (
	introWindowSeconds = 480.0
	introGapMinSeconds = 12.0
	introGapMaxSeconds = 120.0
	musicMinSeconds    = 12.0
	musicMaxSeconds    = 90.0
	musicRunGapSeconds = 2.0
	coldOpenMinSeconds = 8.0
	introLeadSeconds   = 3.0
	chapterGapSeconds  = 6.0
	minSplitSeconds    = 45.0
	minPieceSeconds    = 20.0
)

// Segment is one cold open or chapter. Start and End are cue bounds.
type Segment struct {
	Index  int     `json:"index"`
	Kind   string  `json:"kind"`
	Start  float64 `json:"start"`
	End    float64 `json:"end"`
	Reason string  `json:"reason"`
}

// Result is the intro exclusion and the ordered segments.
type Result struct {
	IntroExcluded bool      `json:"intro_excluded"`
	IntroStart    float64   `json:"intro_start"`
	IntroEnd      float64   `json:"intro_end"`
	Segments      []Segment `json:"segments"`
}

type introSpan struct {
	start, end float64
	found      bool
}

type piece struct {
	lo, hi int
	reason string
}

var handoffPrefixes = []string{
	"welcome back",
	"lets bring in",
	"coming up",
	"our next guest",
	"stick around",
	"after the break",
	"well be right back",
	"hey everybody",
	"good evening",
	"alright folks",
}

// Detect returns cold-open and chapter segments for cues in timeline order.
// An empty cue list returns a zero Result.
func Detect(cues []captions.Cue) Result {
	if len(cues) == 0 {
		return Result{}
	}
	hit := findIntro(cues)
	if !hit.found || !acceptIntro(cues, hit) {
		return indexSegments(Result{Segments: chapters(cues, "continuous")})
	}
	var segs []Segment
	reason := "continuous"
	if hit.start-cues[0].Start >= coldOpenMinSeconds {
		if before := cuesStartingBefore(cues, hit.start); len(before) > 0 {
			segs = append(segs, Segment{
				Kind:   "cold_open",
				Start:  before[0].Start,
				End:    before[len(before)-1].End,
				Reason: "speech before the intro package",
			})
		}
	} else {
		reason = "after the intro package"
	}
	segs = append(segs, chapters(cuesAtOrAfter(cues, hit.end), reason)...)
	return indexSegments(Result{
		IntroExcluded: true,
		IntroStart:    hit.start,
		IntroEnd:      hit.end,
		Segments:      segs,
	})
}

func acceptIntro(cues []captions.Cue, hit introSpan) bool {
	if hit.start-cues[0].Start >= coldOpenMinSeconds {
		return true
	}
	return hit.start <= introLeadSeconds
}

func findIntro(cues []captions.Cue) introSpan {
	var best introSpan
	consider := func(start, end float64) {
		if end < start {
			return
		}
		if !best.found || start < best.start {
			best = introSpan{start: start, end: end, found: true}
		}
	}
	runFrom := -1
	runTo := -1
	flush := func() {
		if runFrom < 0 {
			return
		}
		start := cues[runFrom].Start
		end := cues[runTo].End
		dur := end - start
		if start < introWindowSeconds && dur >= musicMinSeconds && dur <= musicMaxSeconds {
			consider(start, end)
		}
		runFrom, runTo = -1, -1
	}
	for i := 0; i < len(cues); i++ {
		if cues[i].Start >= introWindowSeconds {
			break
		}
		if isMusicMarker(cues[i].Text) {
			if runFrom < 0 {
				runFrom, runTo = i, i
			} else if cues[i].Start-cues[runTo].End < musicRunGapSeconds {
				runTo = i
			} else {
				flush()
				runFrom, runTo = i, i
			}
		} else {
			flush()
		}
		if i+1 < len(cues) && cues[i].End < introWindowSeconds {
			gap := cues[i+1].Start - cues[i].End
			if gap >= introGapMinSeconds && gap <= introGapMaxSeconds {
				consider(cues[i].End, cues[i+1].Start)
			}
		}
	}
	flush()
	return best
}

func chapters(cues []captions.Cue, firstReason string) []Segment {
	if len(cues) == 0 {
		return nil
	}
	pieces := []piece{{lo: 0, reason: firstReason}}
	for i := 0; i < len(cues)-1; i++ {
		gap := cues[i+1].Start - cues[i].End
		handoff := isHandoff(cues[i+1].Text)
		if gap < chapterGapSeconds && !handoff {
			continue
		}
		cur := len(pieces) - 1
		// Keep the open piece intact until it is long enough to stand alone.
		if cues[i].End-cues[pieces[cur].lo].Start < minSplitSeconds {
			continue
		}
		pieces[cur].hi = i
		reason := "silence"
		if handoff {
			reason = "handoff"
		}
		pieces = append(pieces, piece{lo: i + 1, reason: reason})
	}
	pieces[len(pieces)-1].hi = len(cues) - 1
	pieces = mergeShortPieces(cues, pieces)
	out := make([]Segment, 0, len(pieces))
	for _, p := range pieces {
		if p.lo < 0 || p.hi < p.lo || p.hi >= len(cues) {
			continue
		}
		out = append(out, Segment{
			Kind:   "chapter",
			Start:  cues[p.lo].Start,
			End:    cues[p.hi].End,
			Reason: p.reason,
		})
	}
	return out
}

func mergeShortPieces(cues []captions.Cue, pieces []piece) []piece {
	i := 0
	for i < len(pieces) {
		if cues[pieces[i].hi].End-cues[pieces[i].lo].Start >= minPieceSeconds {
			i++
			continue
		}
		if i+1 < len(pieces) {
			pieces[i+1].lo = pieces[i].lo
			pieces[i+1].reason = pieces[i].reason
			pieces = append(pieces[:i], pieces[i+1:]...)
			continue
		}
		if i > 0 {
			pieces[i-1].hi = pieces[i].hi
			pieces = pieces[:i]
			continue
		}
		i++
	}
	return pieces
}

func cuesStartingBefore(cues []captions.Cue, t float64) []captions.Cue {
	for i, c := range cues {
		if c.Start >= t {
			return cues[:i]
		}
	}
	return cues
}

func cuesAtOrAfter(cues []captions.Cue, t float64) []captions.Cue {
	for i, c := range cues {
		if c.Start >= t {
			return cues[i:]
		}
	}
	return nil
}

func indexSegments(r Result) Result {
	if len(r.Segments) == 0 {
		r.Segments = nil
		return r
	}
	for i := range r.Segments {
		r.Segments[i].Index = i + 1
	}
	return r
}

func isMusicMarker(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || strings.ContainsRune(trimmed, '♪') {
		return true
	}
	if !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "]") || len(trimmed) < 2 {
		return false
	}
	return containsMusicWord(strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1])))
}

func containsMusicWord(s string) bool {
	start := -1
	for i := 0; i <= len(s); i++ {
		letter := i < len(s) && s[i] >= 'a' && s[i] <= 'z'
		if letter {
			if start < 0 {
				start = i
			}
			continue
		}
		if start < 0 {
			continue
		}
		switch s[start:i] {
		case "music", "theme", "intro", "song":
			return true
		}
		start = -1
	}
	return false
}

func isHandoff(text string) bool {
	norm := normalizeCue(text)
	for _, prefix := range handoffPrefixes {
		if norm == prefix || strings.HasPrefix(norm, prefix+" ") {
			return true
		}
	}
	return false
}

func normalizeCue(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	space := true
	for _, r := range strings.ToLower(text) {
		switch r {
		case '\'', '\u2019', '\u2018', '\u02bc', '\u2032':
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
			continue
		}
		if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}
