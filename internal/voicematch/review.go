package voicematch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/speakeridentity"
)

const (
	maxReviewPageSize = 100
	maxReviewOffset   = 100000
)

// ReviewSnippet identifies a short audio span that can be played by the caller.
type ReviewSnippet struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// ReviewCandidate is one current-version candidate awaiting a human decision.
type ReviewCandidate struct {
	VideoID           string          `json:"video_id"`
	SourceFingerprint string          `json:"source_fingerprint"`
	TurnHash          string          `json:"turn_hash"`
	Speaker           string          `json:"speaker"`
	PersonID          string          `json:"person_id"`
	PersonName        string          `json:"person_name"`
	Score             float64         `json:"score"`
	RunnerUpPersonID  string          `json:"runner_up_person_id,omitempty"`
	RunnerUpName      string          `json:"runner_up_name,omitempty"`
	RunnerUpScore     *float64        `json:"runner_up_score,omitempty"`
	Margin            float64         `json:"margin"`
	SpeechSeconds     float64         `json:"speech_seconds"`
	Snippets          []ReviewSnippet `json:"snippets"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

// ReviewPage is a bounded tenant-scoped page of review candidates.
type ReviewPage struct {
	Items      []ReviewCandidate `json:"items"`
	NextOffset int               `json:"next_offset,omitempty"`
}

// ListReviews returns only current, nondeleted candidates for a person in a tenant.
func (s *DBStore) ListReviews(ctx context.Context, tenantID, personID string, limit, offset int) (ReviewPage, error) {
	if err := s.ready(); err != nil {
		return ReviewPage{}, err
	}
	tenant, err := parseID(tenantID)
	if err != nil {
		return ReviewPage{}, fmt.Errorf("invalid tenant uuid")
	}
	person, err := parseID(personID)
	if err != nil {
		return ReviewPage{}, fmt.Errorf("invalid person uuid")
	}
	if limit < 1 || limit > maxReviewPageSize || offset < 0 || offset > maxReviewOffset {
		return ReviewPage{}, fmt.Errorf("invalid review page bounds")
	}
	q := s.dbc.Queries(ctx)
	allowed, err := q.CheckSpeakerMatchProfileScope(ctx, &db.CheckSpeakerMatchProfileScopeParams{TenantID: tenant, PersonID: person})
	if err != nil {
		return ReviewPage{}, err
	}
	if !allowed {
		return ReviewPage{Items: []ReviewCandidate{}}, nil
	}
	rows, err := q.ListSpeakerMatchReviews(ctx, &db.ListSpeakerMatchReviewsParams{TenantID: tenant, PersonID: person, PageLimit: int32(limit), PageOffset: int32(offset)})
	if err != nil {
		return ReviewPage{}, err
	}
	page := ReviewPage{Items: make([]ReviewCandidate, 0, len(rows))}
	for _, row := range rows {
		if row == nil {
			continue
		}
		item := ReviewCandidate{
			VideoID: idString(row.VideoID), SourceFingerprint: row.SourceFingerprint,
			TurnHash: row.TurnHash, Speaker: row.Speaker, PersonID: idString(row.PersonID),
			PersonName: row.PersonName, Score: row.Score, RunnerUpName: row.RunnerUpName,
			RunnerUpScore: row.RunnerUpScore, Margin: row.Margin, SpeechSeconds: row.SpeechSeconds,
			Snippets: []ReviewSnippet{}, UpdatedAt: row.UpdatedAt.Time.UTC(),
		}
		if row.RunnerUpPersonID.Valid {
			item.RunnerUpPersonID = row.RunnerUpPersonID.String()
		}
		if err := json.Unmarshal(row.Snippets, &item.Snippets); err != nil {
			return ReviewPage{}, fmt.Errorf("decode review snippets: %w", err)
		}
		page.Items = append(page.Items, item)
	}
	if len(page.Items) == limit && offset+limit <= maxReviewOffset {
		page.NextOffset = offset + limit
	}
	return page, nil
}

// CountReviews returns the number of visible current-version proposals for a scoped person.
func (s *DBStore) CountReviews(ctx context.Context, tenantID, personID string) (int, error) {
	if err := s.ready(); err != nil {
		return 0, err
	}
	tenant, err := parseID(tenantID)
	if err != nil {
		return 0, fmt.Errorf("invalid tenant uuid")
	}
	person, err := parseID(personID)
	if err != nil {
		return 0, fmt.Errorf("invalid person uuid")
	}
	allowed, err := s.dbc.Queries(ctx).CheckSpeakerMatchProfileScope(ctx, &db.CheckSpeakerMatchProfileScopeParams{TenantID: tenant, PersonID: person})
	if err != nil || !allowed {
		return 0, err
	}
	count, err := s.dbc.Queries(ctx).CountSpeakerMatchReviews(ctx, &db.CountSpeakerMatchReviewsParams{TenantID: tenant, PersonID: person})
	return int(count), err
}

// ReviewDecision identifies a versioned proposal decision. ActorID must come from the authenticated caller.
type ReviewDecision struct {
	TenantID          string
	VideoID           string
	SourceFingerprint string
	TurnHash          string
	Speaker           string
	PersonID          string
	ActorID           string
}

// RejectReview suppresses exactly this candidate for this diarization version and removes its auto label.
func (s *DBStore) RejectReview(ctx context.Context, in ReviewDecision) error {
	if err := s.ready(); err != nil {
		return err
	}
	tenant, video, person, actor, err := decisionIDs(in)
	if err != nil {
		return err
	}
	in.Speaker = strings.TrimSpace(in.Speaker)
	if in.Speaker == "" || strings.TrimSpace(in.SourceFingerprint) == "" || strings.TrimSpace(in.TurnHash) == "" {
		return ErrInvalidInput
	}
	tx, err := s.dbc.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	current, err := q.LockSpeakerMatchReviewVersion(ctx, video)
	if isMissing(err) {
		return ErrStale
	}
	if err != nil {
		return err
	}
	if current.TenantID != tenant || current.SourceFingerprint != in.SourceFingerprint || current.TurnHash != in.TurnHash {
		return ErrStale
	}
	allowed, err := q.CheckSpeakerMatchProfileScope(ctx, &db.CheckSpeakerMatchProfileScopeParams{TenantID: tenant, PersonID: person})
	if err != nil {
		return err
	}
	if !allowed {
		return ErrInvalidInput
	}
	turns, err := decodeTurns(current.Turns)
	if err != nil {
		return err
	}
	if _, _, spans := MeasureSpeaker(turns, in.Speaker); len(spans) == 0 {
		return ErrStale
	}
	identities, err := q.ListVideoSpeakerIdentities(ctx, &db.ListVideoSpeakerIdentitiesParams{VideoID: video, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash})
	if err != nil {
		return err
	}
	for _, identity := range identities {
		if identity != nil && identity.Speaker == in.Speaker {
			return speakeridentity.ErrInvalidInput
		}
	}
	if err := q.InsertSpeakerMatchRejection(ctx, &db.InsertSpeakerMatchRejectionParams{VideoID: video, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Speaker: in.Speaker, PersonID: person, ActorID: actor}); err != nil {
		return err
	}
	if err := q.DeleteRejectedVoiceAutoMatch(ctx, &db.DeleteRejectedVoiceAutoMatchParams{VideoID: video, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Speaker: in.Speaker, PersonID: person}); err != nil {
		return err
	}
	if err := q.DeleteSpeakerMatchProposal(ctx, &db.DeleteSpeakerMatchProposalParams{VideoID: video, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Speaker: in.Speaker, PersonID: person}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AssignReview confirms/assigns the candidate using the authoritative human identity store.
func (s *DBStore) AssignReview(ctx context.Context, in ReviewDecision) (speakeridentity.State, error) {
	return s.assignReview(ctx, in)
}

// ConfirmReview is the candidate-confirmation spelling used by review clients.
func (s *DBStore) ConfirmReview(ctx context.Context, in ReviewDecision) (speakeridentity.State, error) {
	return s.assignReview(ctx, in)
}

func (s *DBStore) assignReview(ctx context.Context, in ReviewDecision) (speakeridentity.State, error) {
	if err := s.ready(); err != nil {
		return speakeridentity.State{}, err
	}
	tenant, video, person, actor, err := decisionIDs(in)
	if err != nil {
		return speakeridentity.State{}, err
	}
	state, err := speakeridentity.Save(ctx, s.dbc, speakeridentity.SaveInput{
		VideoID: video, ExpectedTenantID: tenant, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash,
		Speaker: strings.TrimSpace(in.Speaker), PersonID: person, ActorID: actor,
	})
	if err != nil {
		return speakeridentity.State{}, err
	}
	return state, nil
}

func decisionIDs(in ReviewDecision) (tenant, video, person, actor pgtype.UUID, err error) {
	tenant, err = parseID(in.TenantID)
	if err != nil {
		return tenant, video, person, actor, ErrInvalidInput
	}
	video, err = parseID(in.VideoID)
	if err != nil {
		return tenant, video, person, actor, ErrInvalidInput
	}
	person, err = parseID(in.PersonID)
	if err != nil {
		return tenant, video, person, actor, ErrInvalidInput
	}
	actor, err = parseID(in.ActorID)
	if err != nil {
		return tenant, video, person, actor, ErrActorRequired
	}
	return
}

func isMissing(err error) bool { return errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) }

func reviewSnippets(turns []analysistimeline.Turn, speaker string) []ReviewSnippet {
	spans := soloEnrollmentSpans(turns, speaker, 0, math.MaxFloat64)
	if len(spans) == 0 {
		return []ReviewSnippet{}
	}
	// Prefer representative spans with enough context, then return them chronologically.
	candidates := make([]ReviewSnippet, 0, len(spans))
	for _, span := range spans {
		start, end := span.Start, span.End
		if end-start > 8 {
			end = start + 8
		}
		if end-start >= 1.5 {
			candidates = append(candidates, ReviewSnippet{Start: start, End: end})
		}
	}
	if len(candidates) == 0 {
		span := spans[0]
		candidates = append(candidates, ReviewSnippet{Start: span.Start, End: span.End})
	}
	if len(candidates) > 3 {
		// Select evenly across the speaker's timeline without losing chronological order.
		selected := make([]ReviewSnippet, 0, 3)
		for _, i := range []int{0, (len(candidates) - 1) / 2, len(candidates) - 1} {
			selected = append(selected, candidates[i])
		}
		candidates = selected
	}
	return candidates
}
