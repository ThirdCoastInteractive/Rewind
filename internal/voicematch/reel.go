package voicematch

import (
	"math"
	"sort"
	"strings"

	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/pkg/captions"
)

const (
	SpeakerReelMinSeconds = 3
	SpeakerReelMaxSeconds = 8
	SpeakerReelGapSeconds = 0.5
	SpeakerReelDefaultMax = 10
)

// SpeakerReelSnippet is a selected timeline span and optional matching transcript text.
type SpeakerReelSnippet struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// PickSpeakerReel selects the longest clean spans first, avoids nearby spans, then returns them in time order.
func PickSpeakerReel(turns []analysistimeline.Turn, speaker string, maxSnippets int, cues []captions.Cue) []SpeakerReelSnippet {
	want := strings.TrimSpace(speaker)
	if want == "" {
		return nil
	}
	// Reels and enrollment must use the same solo intervals. Preserve the
	// case-insensitive lookup without changing the caller's speaker labels.
	normalized := make([]analysistimeline.Turn, 0, len(turns))
	for _, t := range turns {
		if !finiteSeconds(t.Start) || !finiteSeconds(t.End) || t.Start < 0 || t.End <= t.Start {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(t.Speaker), want) {
			t.Speaker = want
		}
		normalized = append(normalized, t)
	}
	spans := soloEnrollmentSpans(normalized, want, 0, math.MaxFloat64)
	candidates := make([]SpeakerReelSnippet, 0, len(spans))
	for _, turn := range spans {
		duration := turn.End - turn.Start
		if duration < SpeakerReelMinSeconds || turn.Start < 0 {
			continue
		}
		end := turn.End
		if duration > SpeakerReelMaxSeconds {
			end = turn.Start + SpeakerReelMaxSeconds
		}
		candidates = append(candidates, SpeakerReelSnippet{Start: turn.Start, End: end, Text: speakerReelText(cues, turn.Start, end)})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		di, dj := candidates[i].End-candidates[i].Start, candidates[j].End-candidates[j].Start
		if di != dj {
			return di > dj
		}
		return candidates[i].Start < candidates[j].Start
	})
	limit := maxSnippets
	if limit < 1 || limit > SpeakerReelDefaultMax {
		limit = SpeakerReelDefaultMax
	}
	chosen := make([]SpeakerReelSnippet, 0, limit)
	for _, candidate := range candidates {
		if len(chosen) >= limit {
			break
		}
		conflict := false
		for _, have := range chosen {
			if candidate.Start <= have.End+SpeakerReelGapSeconds && have.Start <= candidate.End+SpeakerReelGapSeconds {
				conflict = true
				break
			}
		}
		if !conflict {
			chosen = append(chosen, candidate)
		}
	}
	sort.SliceStable(chosen, func(i, j int) bool { return chosen[i].Start < chosen[j].Start })
	return chosen
}

func speakerReelText(cues []captions.Cue, start, end float64) string {
	if len(cues) == 0 || end <= start {
		return ""
	}
	mid := (start + end) / 2
	for _, cue := range cues {
		if math.IsNaN(cue.Start) || math.IsNaN(cue.End) || cue.End < cue.Start {
			continue
		}
		if mid < cue.Start || mid > cue.End {
			continue
		}
		return strings.TrimSpace(cue.Text)
	}
	return ""
}

// matchingTargetEmbeddings keeps whole-current-source evidence as the only input
// to candidate scoring. Range embeddings train their exact reference and must not
// leak back into matching for the source from which they were enrolled.
func matchingTargetEmbeddings(embeddings []Embedding) map[string][]Embedding {
	out := make(map[string][]Embedding)
	for _, embedding := range embeddings {
		if embedding.ReferenceID.Valid {
			continue
		}
		key := strings.TrimSpace(embedding.Speaker)
		out[key] = append(out[key], embedding)
	}
	return out
}
