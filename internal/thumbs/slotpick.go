package thumbs

import (
	"math"
	"sort"
	"strings"

	"thirdcoast.systems/rewind/internal/thumbtmpl"
)

const (
	eyesClosedBelow   = 0.2
	eyesClosedPenalty = 1.0
	// emotionMatchBonus outweighs sharpness, intensity, and a source-pixel box
	// so a requested emotion is preferred without inventing a label.
	emotionMatchBonus = 1e9
)

// ScoreCandidate scores c for want. Higher is better.
// Sharpness, intensity, and box area each raise the score.
// A nil EyesOpen is not penalized. EyesOpen below 0.2 is.
// When want names an emotion, a candidate with that emotion scores higher.
// The score does not invent an emotion label.
func ScoreCandidate(c thumbtmpl.FrameCandidate, want thumbtmpl.SubjectRequest) float64 {
	score := finite(c.Sharpness) + finite(c.Intensity) + boxArea(c)
	if c.EyesOpen != nil && *c.EyesOpen < eyesClosedBelow {
		score -= eyesClosedPenalty
	}
	if emotionMatch(c, want) {
		score += emotionMatchBonus
	}
	return score
}

// PickCandidates returns up to n frames for want, best first, and any warnings.
// n of 0 or less means 1, except two_people, which defaults to 2 and never
// returns more than 2. two_people keeps different PersonIDs when it can.
// RequestExtreme orders by intensity, then score. RequestSpeaker and
// RequestPerson keep only that speaker or person. An empty speaker match is
// a valid result. WarnEmotionMissing is added once when every candidate
// emotion is empty, except when a speaker filter removed every candidate.
func PickCandidates(cands []thumbtmpl.FrameCandidate, want thumbtmpl.SubjectRequest, n int) ([]thumbtmpl.FrameCandidate, []thumbtmpl.Warning) {
	kind := want.Kind
	if kind == "" {
		kind = thumbtmpl.RequestAny
	}
	pool := filterCandidates(cands, kind, want)
	warnings := emotionWarnings(cands, kind, len(pool))
	ranked := append([]thumbtmpl.FrameCandidate(nil), pool...)
	sortCandidates(ranked, kind, want)
	return takeCandidates(ranked, kind, pickLimit(kind, n)), warnings
}

func filterCandidates(cands []thumbtmpl.FrameCandidate, kind string, want thumbtmpl.SubjectRequest) []thumbtmpl.FrameCandidate {
	switch kind {
	case thumbtmpl.RequestSpeaker:
		speaker := strings.TrimSpace(want.Speaker)
		out := make([]thumbtmpl.FrameCandidate, 0, len(cands))
		for _, c := range cands {
			if strings.TrimSpace(c.Speaker) == speaker {
				out = append(out, c)
			}
		}
		return out
	case thumbtmpl.RequestPerson:
		id := strings.TrimSpace(want.PersonID)
		out := make([]thumbtmpl.FrameCandidate, 0, len(cands))
		for _, c := range cands {
			if strings.TrimSpace(c.PersonID) == id {
				out = append(out, c)
			}
		}
		return out
	default:
		return cands
	}
}

func emotionWarnings(cands []thumbtmpl.FrameCandidate, kind string, matched int) []thumbtmpl.Warning {
	if len(cands) == 0 {
		return nil
	}
	if kind == thumbtmpl.RequestSpeaker && matched == 0 {
		return nil
	}
	for _, c := range cands {
		if strings.TrimSpace(c.Emotion) != "" {
			return nil
		}
	}
	return []thumbtmpl.Warning{{
		Code:   thumbtmpl.WarnEmotionMissing,
		Detail: "every candidate emotion is empty",
	}}
}

func pickLimit(kind string, n int) int {
	if kind == thumbtmpl.RequestTwoPeople {
		if n <= 0 || n > 2 {
			return 2
		}
		return n
	}
	if n <= 0 {
		return 1
	}
	return n
}

func sortCandidates(ranked []thumbtmpl.FrameCandidate, kind string, want thumbtmpl.SubjectRequest) {
	sort.SliceStable(ranked, func(i, j int) bool {
		return rankBefore(ranked[i], ranked[j], kind, want)
	})
}

func rankBefore(a, b thumbtmpl.FrameCandidate, kind string, want thumbtmpl.SubjectRequest) bool {
	if kind == thumbtmpl.RequestExtreme && a.Intensity != b.Intensity {
		return a.Intensity > b.Intensity
	}
	return ScoreCandidate(a, want) > ScoreCandidate(b, want)
}

func takeCandidates(ranked []thumbtmpl.FrameCandidate, kind string, limit int) []thumbtmpl.FrameCandidate {
	out := make([]thumbtmpl.FrameCandidate, 0, limit)
	if kind == thumbtmpl.RequestTwoPeople {
		seen := map[string]struct{}{}
		for _, c := range ranked {
			id := strings.TrimSpace(c.PersonID)
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, c)
			if len(out) == limit {
				break
			}
		}
		return out
	}
	if limit > len(ranked) {
		limit = len(ranked)
	}
	return append(out, ranked[:limit]...)
}

func emotionMatch(c thumbtmpl.FrameCandidate, want thumbtmpl.SubjectRequest) bool {
	name := strings.TrimSpace(want.Emotion)
	if name == "" {
		return false
	}
	return strings.TrimSpace(c.Emotion) == name
}

func boxArea(c thumbtmpl.FrameCandidate) float64 {
	w := finite(c.Box[2])
	h := finite(c.Box[3])
	if w <= 0 || h <= 0 {
		return 0
	}
	return w * h
}

func finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
