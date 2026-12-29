package voicematch

import (
	"sort"
)

const maxDecisionSpeakers = 64
const maxDecisionCandidates = 8

type CandidateEvidence struct {
	ProfileID            string  `json:"profile_id"`
	PersonID             string  `json:"person_id"`
	Score                float64 `json:"score"`
	References           int     `json:"references,omitempty"`
	SupportingReferences int     `json:"supporting_references,omitempty"`
	LinkedMetadata       bool    `json:"linked_metadata"`
	Rejected             bool    `json:"rejected,omitempty"`
}
type SpeakerDecision struct {
	AcceptanceRule          string              `json:"acceptance_rule,omitempty"`
	IndependentRecordings   int                 `json:"independent_recordings,omitempty"`
	VerifiedSplits          int                 `json:"verified_splits,omitempty"`
	CenteredReviewProfileID string              `json:"centered_review_profile_id,omitempty"`
	Speaker                 string              `json:"speaker"`
	Reason                  string              `json:"reason"`
	Margin                  *float64            `json:"margin,omitempty"`
	Candidates              []CandidateEvidence `json:"candidates,omitempty"`
	LinkedCandidates        []CandidateEvidence `json:"linked_candidates,omitempty"`
}
type DecisionEvidence struct {
	TotalSpeakers   int               `json:"total_speakers"`
	AcceptedMatches int               `json:"accepted_matches"`
	ScoreThreshold  float64           `json:"score_threshold"`
	MarginThreshold float64           `json:"margin_threshold"`
	Decisions       []SpeakerDecision `json:"decisions"`
	Truncated       bool              `json:"truncated"`
}

func (e *DecisionEvidence) add(d SpeakerDecision) {
	if len(e.Decisions) >= maxDecisionSpeakers {
		e.Truncated = true
		return
	}
	e.Decisions = append(e.Decisions, d)
}
func describeDecision(speaker string, scores []candidateScore, metadata map[string]bool) SpeakerDecision {
	byProfile := map[string]candidateScore{}
	for _, candidate := range scores {
		key := candidate.profileID.String()
		if old, ok := byProfile[key]; !ok || candidate.score > old.score {
			byProfile[key] = candidate
		}
	}
	ranked := make([]candidateScore, 0, len(byProfile))
	for _, candidate := range byProfile {
		ranked = append(ranked, candidate)
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score == ranked[j].score {
			return ranked[i].profileID.String() < ranked[j].profileID.String()
		}
		return ranked[i].score > ranked[j].score
	})
	d := SpeakerDecision{Speaker: speaker, Reason: "no_eligible_reference"}
	var winner *candidateScore
	for index, candidate := range ranked {
		c := CandidateEvidence{ProfileID: candidate.profileID.String(), PersonID: candidate.personID.String(), Score: candidate.score, LinkedMetadata: metadata[candidate.personID.String()], Rejected: candidate.rejected, References: candidate.support.total, SupportingReferences: candidate.support.supporting}
		if winner == nil && !candidate.rejected {
			winner = &ranked[index]
		}
		if index < maxDecisionCandidates {
			d.Candidates = append(d.Candidates, c)
		}
		if c.LinkedMetadata && len(d.LinkedCandidates) < maxDecisionCandidates {
			d.LinkedCandidates = append(d.LinkedCandidates, c)
		}
	}
	if len(ranked) == 0 {
		return d
	}
	if winner == nil {
		d.Reason = "rejected_candidate"
		return d
	}
	margin := 2.0
	for _, candidate := range ranked {
		if candidate.profileID == winner.profileID {
			continue
		}
		if candidateMargin := winner.score - candidate.score; candidateMargin < margin {
			margin = candidateMargin
		}
	}
	d.Margin = &margin
	d.Reason = "below_score_threshold"
	if winner.score < minimumScore {
		return d
	}
	d.Reason = "ambiguous"
	if margin < minimumMargin {
		return d
	}
	if winner.support.conflicted() {
		d.Reason = "conflicting_references"
		return d
	}
	d.Reason = "accepted"
	return d
}
