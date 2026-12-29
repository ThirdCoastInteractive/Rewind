package voicematch

import (
	"math"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
)

// Voiceprint status values. Matching stays on the resemblyzer gates in this
// package (3 samples, 12 seconds, score 0.85, margin 0.10). The voiceprint
// spec's 0.55 and 0.08 ECAPA numbers are not used.
const (
	StatusPartial      = "partial"
	StatusEnrolled     = "enrolled"
	StatusWouldEnroll  = "would_enroll"
	StatusRelabeled    = "relabeled"
	StatusWouldRelabel = "would_relabel"
	StatusAmbiguous    = "ambiguous"
	StatusUnmatched    = "unmatched"
	StatusUnchanged    = "unchanged"
)

const (
	// manualNameStays is why a relabel leaves a human label alone.
	manualNameStays = "manual name stays"
	// embeddingTooShort is why a speaker embedding cannot be matched.
	embeddingTooShort = "speaker embedding is below 3 samples or 12 seconds"
	// embeddingMissing is why a speaker has nothing to score.
	embeddingMissing = "speaker has no voice embedding"
)

// SpeechTurn is one diarized interval for a single speaker.
type SpeechTurn struct {
	Start   float64
	End     float64
	Speaker string
}

// ManualName is a human label already stored for one speaker on one video.
// A different person would replace it. The same person does not.
type ManualName struct {
	PersonID string
	Name     string
}

// Voiceprint is the one profile for a person. Profiles are keyed by person id,
// never by a show creator.
type Voiceprint struct {
	ID            string
	PersonID      string
	Name          string
	Model         string
	SampleCount   int
	SpeechSeconds float64
	Videos        []string
	Version       int
	UpdatedAt     string
}

// EnrollRequest enrolls one diarized speaker on one video into one person's profile.
type EnrollRequest struct {
	AssembleFragments bool
	SampleSpans       []SampleSpan
	PersonID          string
	VideoID           string
	Speaker           string
	ActorID           string
	DryRun            bool
}

// EnrollResult is the enrollment decision. Partial and dry-run results write nothing.
type EnrollResult struct {
	ReferenceID          string
	TranscriptHash       string
	Status               string
	DryRun               bool
	PersonID             string
	Name                 string
	VoiceprintID         string
	Model                string
	SampleCount          int
	SpeechSeconds        float64
	MinimumSamples       int
	MinimumSpeechSeconds float64
	Version              int
	Videos               []string
}

// PersonCandidate is one person a speaker resembled.
type PersonCandidate struct {
	PersonID string
	Name     string
	Score    float64
	Margin   float64
}

// RelabelRequest assigns one enrolled person to one diarization speaker on one video.
type RelabelRequest struct {
	PersonID string // Optional; omitted scores every eligible enrolled person.
	VideoID  string
	Speaker  string
	DryRun   bool
}

// RelabelResult lists the turns a relabel would change. Stored is false unless
// this call wrote the auto match for that one video.
type RelabelResult struct {
	Status           string
	Reason           string
	DryRun           bool
	Stored           bool
	WouldLabel       bool
	VideoID          string
	Speaker          string
	PersonID         string
	ProfileID        string
	Turns            []SpeechTurn
	Candidates       []PersonCandidate
	Score            float64
	Margin           float64
	Model            string
	ModelFingerprint string
}

// EnrollFacts is the evidence DecideEnroll needs. The store loads it.
type EnrollFacts struct {
	ShowCreator    bool
	PersonFound    bool
	VideoFound     bool
	TurnsAvailable bool
	SpeakerFound   bool
	Manual         *ManualName
	PersonID       string
	SampleCount    int
	SpeechSeconds  float64
	DryRun         bool
}

// RelabelFacts is the evidence DecideRelabel needs.
type RelabelFacts struct {
	VideoFound       bool
	PersonFound      bool
	SpeakerFound     bool
	Manual           bool
	EmbeddingReady   bool
	PartialReason    string
	PersonID         string
	VideoID          string
	Speaker          string
	ModelFingerprint string
	DryRun           bool
	Turns            []SpeechTurn
	Scores           []personScore
}

type personScore struct {
	personID  string
	name      string
	profileID pgtype.UUID
	score     float64
	rejected  bool
	support   referenceSupport
}

// MeasureSpeaker sums one speaker's turns. Other speakers are ignored.
func MeasureSpeaker(turns []analysistimeline.Turn, speaker string) (samples int, seconds float64, spans []SpeechTurn) {
	speaker = strings.TrimSpace(speaker)
	for _, turn := range turns {
		if strings.TrimSpace(turn.Speaker) != speaker {
			continue
		}
		dur := turn.End - turn.Start
		if dur <= 0 || math.IsNaN(dur) || math.IsInf(dur, 0) {
			continue
		}
		samples++
		seconds += dur
		spans = append(spans, SpeechTurn{Start: turn.Start, End: turn.End, Speaker: speaker})
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].Start == spans[j].Start {
			return spans[i].End < spans[j].End
		}
		return spans[i].Start < spans[j].Start
	})
	return samples, seconds, spans
}

// DecideEnroll applies the resemblyzer enrollment minimums. A short span is
// partial and must not be stored. A human label for someone else is refused.
// A show creator is never enrolled.
func DecideEnroll(f EnrollFacts) (string, error) {
	if f.ShowCreator {
		return "", ErrShowCreator
	}
	if !f.PersonFound {
		return "", ErrPersonNotFound
	}
	if !f.VideoFound {
		return "", ErrVideoNotFound
	}
	if !f.TurnsAvailable {
		return "", ErrTurnsMissing
	}
	if !f.SpeakerFound {
		return "", ErrSpeakerNotFound
	}
	if f.Manual != nil && !sameID(f.Manual.PersonID, f.PersonID) {
		return "", ErrHumanLabel
	}
	if f.SampleCount < minimumSamples || f.SpeechSeconds < minimumSpeechSeconds {
		return StatusPartial, nil
	}
	if f.DryRun {
		return StatusWouldEnroll, nil
	}
	return StatusEnrolled, nil
}

// DecideRelabel scores one speaker against enrolled people with the live
// resemblyzer gates. Two close people become candidates and store nothing.
// A manual name is left as it is. Turns belong only to the requested video.
func DecideRelabel(f RelabelFacts) (RelabelResult, error) {
	out := RelabelResult{
		DryRun:           f.DryRun,
		VideoID:          strings.TrimSpace(f.VideoID),
		Speaker:          strings.TrimSpace(f.Speaker),
		PersonID:         strings.TrimSpace(f.PersonID),
		Model:            Model,
		ModelFingerprint: strings.TrimSpace(f.ModelFingerprint),
		Turns:            []SpeechTurn{},
	}
	if !f.VideoFound || (out.PersonID != "" && !f.PersonFound) || !f.SpeakerFound {
		return RelabelResult{}, ErrNotFound
	}
	if f.Manual {
		out.Status = StatusUnchanged
		out.Reason = manualNameStays
		return out, nil
	}
	if !f.EmbeddingReady {
		out.Status = StatusPartial
		out.Reason = f.PartialReason
		if out.Reason == "" {
			out.Reason = embeddingTooShort
		}
		return out, nil
	}
	collapsed := collapsePeople(f.Scores)
	visible := make([]personScore, 0, len(collapsed))
	for _, candidate := range collapsed {
		if !candidate.rejected {
			visible = append(visible, candidate)
		}
	}
	if out.PersonID == "" {
		out.Candidates = rankedCandidates(visible, 5)
	}
	match, ok := chooseRelabelMatch(collapsed, out.PersonID)
	if !ok {
		if candidates := ambiguousCandidates(visible); len(candidates) >= 2 {
			out.Status = StatusAmbiguous
			out.Candidates = candidates
			return out, nil
		}
		out.Status = StatusUnmatched
		if len(visible) > 0 && visible[0].support.conflicted() && visible[0].score >= minimumScore && (out.PersonID == "" || sameID(visible[0].personID, out.PersonID)) {
			out.Reason = "conflicting voice references"
		}
		return out, nil
	}
	winner, found := personByProfile(match.profileID, collapsed)
	if !found || (out.PersonID != "" && !sameID(winner.personID, f.PersonID)) {
		out.Status = StatusUnmatched
		if found && out.PersonID != "" {
			out.Candidates = []PersonCandidate{{PersonID: winner.personID, Name: winner.name, Score: match.score, Margin: match.margin}}
		}
		return out, nil
	}
	out.PersonID = winner.personID
	out.Status = StatusRelabeled
	if f.DryRun {
		out.Status = StatusWouldRelabel
	}
	out.Stored = out.Status == StatusRelabeled
	out.WouldLabel = true
	out.ProfileID = idString(match.profileID)
	out.Score = match.score
	out.Margin = match.margin
	out.Turns = append([]SpeechTurn(nil), f.Turns...)
	if out.Turns == nil {
		out.Turns = []SpeechTurn{}
	}
	return out, nil
}

func collapsePeople(scores []personScore) []personScore {
	best := map[string]personScore{}
	for _, score := range scores {
		if score.personID == "" || math.IsNaN(score.score) || math.IsInf(score.score, 0) {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(score.personID))
		if previous, ok := best[key]; !ok || score.score > previous.score {
			score.personID = key
			best[key] = score
		}
	}
	out := make([]personScore, 0, len(best))
	for _, score := range best {
		out = append(out, score)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].score == out[j].score {
			return out[i].personID < out[j].personID
		}
		return out[i].score > out[j].score
	})
	return out
}

func rankedCandidates(scores []personScore, limit int) []PersonCandidate {
	if limit <= 0 || len(scores) == 0 {
		return []PersonCandidate{}
	}
	if len(scores) > limit {
		scores = scores[:limit]
	}
	out := make([]PersonCandidate, len(scores))
	for i, score := range scores {
		margin := 0.0
		if i+1 < len(scores) {
			margin = score.score - scores[i+1].score
		}
		out[i] = PersonCandidate{PersonID: score.personID, Name: score.name, Score: score.score, Margin: margin}
	}
	return out
}

func asCandidateScores(scores []personScore) []candidateScore {
	out := make([]candidateScore, len(scores))
	for i, score := range scores {
		out[i] = candidateScore{profileID: score.profileID, personID: score.profileID, score: score.score}
	}
	return out
}

// chooseRelabelMatch applies the score and margin gates against every profile,
// including a rejected candidate. A rejection hides that candidate from the
// review response but cannot promote a weaker runner-up into an automatic label.
func chooseRelabelMatch(scores []personScore, requestedPerson string) (selectedMatch, bool) {
	if len(scores) == 0 {
		return selectedMatch{}, false
	}
	var best *personScore
	for i := range scores {
		if scores[i].rejected {
			continue
		}
		if requestedPerson != "" && !sameID(scores[i].personID, requestedPerson) {
			continue
		}
		best = &scores[i]
		break
	}
	if best == nil || best.score < minimumScore || best.support.conflicted() {
		return selectedMatch{}, false
	}
	margin := 2.0
	for i := range scores {
		if scores[i].profileID == best.profileID {
			continue
		}
		candidateMargin := best.score - scores[i].score
		if candidateMargin < margin {
			margin = candidateMargin
		}
	}
	if margin < minimumMargin {
		return selectedMatch{}, false
	}
	return selectedMatch{profileID: best.profileID, score: best.score, margin: margin}, true
}

// ambiguousCandidates reports people the resemblyzer margin will not separate.
// A best score under 0.85 is not a match, including scores the ECAPA spec would keep.
func ambiguousCandidates(collapsed []personScore) []PersonCandidate {
	if len(collapsed) < 2 || collapsed[0].score < minimumScore {
		return nil
	}
	if collapsed[0].score-collapsed[1].score >= minimumMargin {
		return nil
	}
	people := make([]personScore, 0, 2)
	for _, score := range collapsed {
		if collapsed[0].score-score.score >= minimumMargin && score.score < minimumScore {
			break
		}
		if collapsed[0].score-score.score >= minimumMargin {
			continue
		}
		people = append(people, score)
	}
	return rankedCandidates(people, len(people))
}

func personByProfile(profileID pgtype.UUID, scores []personScore) (personScore, bool) {
	for _, score := range scores {
		if score.profileID == profileID {
			return score, true
		}
	}
	return personScore{}, false
}

func sameID(a, b string) bool {
	a = strings.ToLower(strings.TrimSpace(a))
	b = strings.ToLower(strings.TrimSpace(b))
	return a != "" && a == b
}
