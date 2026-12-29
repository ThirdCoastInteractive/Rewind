// Package voicematch manages explicitly enrolled speaker profiles and conservative cross-video voice matches.
package voicematch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const (
	// Model identifies the voice embedding model used by the diarization service.
	Model = "resemblyzer"
	// PromptVersion identifies the voice matching policy version in durable jobs.
	PromptVersion = "voice-match-v3"
	// ReferenceVersion only rebuilds enabled, confirmed references.
	ReferenceVersion = PromptVersion + "-references"
	// Priority places automatic voice attribution behind interactive transcription work.
	Priority = 460
	// RunnablePriority is explicit on-demand voice matching requested by a user.
	RunnablePriority = 100
	// VectorDimensions is the expected size of a normalized speaker embedding.
	VectorDimensions     = 256
	minimumSamples       = 3
	minimumSpeechSeconds = 12.0
	minimumScore         = 0.85
	minimumMargin        = 0.10
)

var (
	// ErrStale indicates that the source or diarization changed before an operation could commit.
	ErrStale = errors.New("speaker diarization changed")
	// ErrInvalidInput indicates malformed enrollment or matching data.
	ErrInvalidInput = errors.New("voice profile input is invalid")
	// ErrIneligible indicates that the current manual speaker has no eligible person.
	ErrIneligible = errors.New("speaker identity is not eligible for voice enrollment")
	// ErrNoProfile indicates that the current manual identity has no voice profile.
	ErrNoProfile = errors.New("speaker has no voice profile")
)

// Embedding carries one speaker embedding and the amount of speech supporting it.
type Embedding struct {
	Speaker       string      `json:"speaker"`
	ReferenceID   pgtype.UUID `json:"reference_id,omitempty"`
	Vector        []float64   `json:"vector"`
	Checks        [][]float64 `json:"checks,omitempty"`
	SampleCount   int         `json:"sample_count"`
	SpeechSeconds float64     `json:"speech_seconds"`
}

// PublishInput identifies the diarization version and voice embeddings produced for it.
type PublishInput struct {
	ReferenceOnly     bool
	JobID             pgtype.UUID
	LeaseToken        pgtype.UUID
	Checkpoint        json.RawMessage
	VideoID           pgtype.UUID
	SourceFingerprint string
	TurnHash          string
	ModelFingerprint  string
	Embeddings        []Embedding
}

// EnrollmentInput enrolls an exact, manually confirmed speaker source.
type EnrollmentInput struct {
	VideoID pgtype.UUID
	// ExpectedPersonID optionally fences enrollment to the person selected by the caller.
	ExpectedPersonID  pgtype.UUID
	ExpectedTenantID  pgtype.UUID
	RangeStartSeconds float64
	RangeEndSeconds   float64
	SampleSpans       []SpeakerReelSnippet
	SourceFingerprint string
	TurnHash          string
	Speaker           string
	Eligibility       string
	ActorID           pgtype.UUID
}

// Profile describes the tenant-scoped voice profile tied to one person.
type Profile struct {
	ID          pgtype.UUID
	TenantID    pgtype.UUID
	PersonID    pgtype.UUID
	Eligibility string
	Enabled     bool
}

// ProfileInfo reports the current profile state for a manually mapped speaker.
type ProfileInfo struct {
	Speaker           string
	PersonID          pgtype.UUID
	PersonName        string
	Eligibility       string
	Enabled           bool
	ReferenceCount    int
	PendingReferences int
	SpeechSeconds     float64
}

// Queue requeues voice extraction for the exact media and diarization version.
func Queue(ctx context.Context, videoID, sourceFingerprint, turnHash string) error {
	videoID = strings.TrimSpace(videoID)
	sourceFingerprint = strings.TrimSpace(sourceFingerprint)
	turnHash = strings.TrimSpace(turnHash)
	if videoID == "" || sourceFingerprint == "" || turnHash == "" {
		return ErrInvalidInput
	}
	return plugin.Requeue(ctx, plugin.Job{
		VideoID: videoID, Kind: "voice_match", Priority: RunnablePriority,
		InputHash: sourceFingerprint + ":" + turnHash, ModelDigest: Model, PromptVersion: PromptVersion,
	})
}

// Enroll records explicit eligibility for a source with a current manual person mapping.
// The source remains pending until the matching voice job publishes usable speech embeddings.
func Enroll(ctx context.Context, dbc *db.DatabaseConnection, in EnrollmentInput) (Profile, error) {
	in.SourceFingerprint = strings.TrimSpace(in.SourceFingerprint)
	in.TurnHash = strings.TrimSpace(in.TurnHash)
	in.Speaker = strings.TrimSpace(in.Speaker)
	in.Eligibility = strings.TrimSpace(in.Eligibility)
	rangeSelected := in.RangeStartSeconds != 0 || in.RangeEndSeconds != 0 || len(in.SampleSpans) != 0
	if dbc == nil || !in.VideoID.Valid || !in.ActorID.Valid || in.SourceFingerprint == "" || in.TurnHash == "" || in.Speaker == "" || utf8.RuneCountInString(in.Speaker) > 100 || (in.Eligibility != "public_figure" && in.Eligibility != "consented") || (rangeSelected && !validEnrollmentRange(in.RangeStartSeconds, in.RangeEndSeconds, in.SampleSpans)) {
		return Profile{}, ErrInvalidInput
	}
	tx, err := dbc.Begin(ctx)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	current, err := q.LockVoiceEnrollmentContext(ctx, &db.LockVoiceEnrollmentContextParams{VideoID: in.VideoID, Speaker: in.Speaker, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash})
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return Profile{}, ErrStale
	}
	if err != nil {
		return Profile{}, err
	}
	if !current.PersonID.Valid {
		return Profile{}, ErrIneligible
	}
	if in.ExpectedPersonID.Valid && current.PersonID != in.ExpectedPersonID {
		return Profile{}, ErrStale
	}
	if in.ExpectedTenantID.Valid && current.TenantID != in.ExpectedTenantID {
		return Profile{}, ErrStale
	}
	var turns []analysistimeline.Turn
	if err := json.Unmarshal(current.Turns, &turns); err != nil {
		return Profile{}, fmt.Errorf("decode diarized speaker turns: %w", err)
	}
	if err := analysistimeline.Validate(&analysistimeline.Timeline{Turns: turns}); err != nil {
		return Profile{}, fmt.Errorf("validate diarized speaker turns: %w", err)
	}
	present := false
	for _, turn := range turns {
		if strings.TrimSpace(turn.Speaker) == in.Speaker {
			present = true
			break
		}
	}
	if !present {
		return Profile{}, ErrStale
	}
	var spans []SpeakerReelSnippet
	var spansJSON []byte
	var endSeconds *float64
	if rangeSelected {
		spans = ClipSpeakerSamples(turns, in.Speaker, in.RangeStartSeconds, in.RangeEndSeconds)
		if !sameSpeakerSamples(spans, in.SampleSpans) {
			return Profile{}, ErrStale
		}
		spansJSON, err = json.Marshal(spans)
		if err != nil {
			return Profile{}, err
		}
		endSeconds = &in.RangeEndSeconds
	} else {
		spansJSON = []byte("[]")
	}
	profile, err := q.UpsertVoiceProfile(ctx, &db.UpsertVoiceProfileParams{TenantID: current.TenantID, PersonID: current.PersonID, Eligibility: in.Eligibility, ActorID: in.ActorID})
	if err != nil {
		return Profile{}, err
	}
	_, err = q.UpsertVoiceProfileReference(ctx, &db.UpsertVoiceProfileReferenceParams{ProfileID: profile.ID, VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Speaker: in.Speaker, ActorID: in.ActorID, SampleStartSeconds: in.RangeStartSeconds, SampleEndSeconds: endSeconds, SampleSpans: spansJSON})
	if err != nil {
		return Profile{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Profile{}, err
	}
	if err := Queue(ctx, in.VideoID.String(), in.SourceFingerprint, in.TurnHash); err != nil {
		return Profile{}, err
	}
	return Profile{ID: profile.ID, TenantID: profile.TenantID, PersonID: profile.PersonID, Eligibility: profile.Eligibility, Enabled: profile.Enabled}, nil
}

// SetEnabled changes profile availability only for a current manual person mapping in the same tenant.
func SetEnabled(ctx context.Context, dbc *db.DatabaseConnection, videoID, actorID, personID pgtype.UUID, enabled bool) error {
	if dbc == nil || !videoID.Valid || !actorID.Valid || !personID.Valid {
		return ErrInvalidInput
	}
	q := dbc.Queries(ctx)
	turns, err := q.GetVoiceMatchTurns(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return ErrStale
	}
	if err != nil {
		return err
	}
	var labels []analysistimeline.Turn
	if err := json.Unmarshal(turns.Turns, &labels); err != nil {
		return fmt.Errorf("decode diarized speaker turns: %w", err)
	}
	if err := analysistimeline.Validate(&analysistimeline.Timeline{Turns: labels}); err != nil {
		return fmt.Errorf("validate diarized speaker turns: %w", err)
	}
	speakers := map[string]bool{}
	for _, turn := range labels {
		speakers[strings.TrimSpace(turn.Speaker)] = true
	}
	matched := false
	for speaker := range speakers {
		rows, err := q.SetVoiceProfileEnabled(ctx, &db.SetVoiceProfileEnabledParams{VideoID: videoID, PersonID: personID, Speaker: speaker, Enabled: enabled, ActorID: actorID})
		if err != nil {
			return err
		}
		matched = matched || rows > 0
	}
	if !matched {
		return ErrIneligible
	}
	return nil
}

// Info returns profile state for the current exact manual speaker mapping.
func Info(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, speaker string) (ProfileInfo, error) {
	if dbc == nil || !videoID.Valid || strings.TrimSpace(speaker) == "" {
		return ProfileInfo{}, ErrInvalidInput
	}
	info, err := dbc.Queries(ctx).GetCurrentVoiceProfileInfo(ctx, &db.GetCurrentVoiceProfileInfoParams{VideoID: videoID, Speaker: strings.TrimSpace(speaker)})
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return ProfileInfo{}, ErrNoProfile
	}
	if err != nil {
		return ProfileInfo{}, err
	}
	return ProfileInfo{Speaker: strings.TrimSpace(speaker), PersonID: info.PersonID, PersonName: info.PersonName, Eligibility: info.Eligibility, Enabled: info.Enabled, ReferenceCount: int(info.ReferenceCount), PendingReferences: int(info.PendingReferences), SpeechSeconds: info.SpeechSeconds}, nil
}

// HasEligibleProfiles reports whether a tenant has an enabled profile with a current usable reference or pending local enrollment.
func HasEligibleProfiles(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (bool, error) {
	if q == nil || !videoID.Valid {
		return false, ErrInvalidInput
	}
	return q.HasEligibleVoiceProfiles(ctx, videoID)
}

// Process stores valid enrolled embeddings and replaces auto matches for one exact diarization version.
// The caller must run it in the worker's locked, fenced transaction.
func Process(ctx context.Context, q *db.Queries, in PublishInput) error {
	in.SourceFingerprint = strings.TrimSpace(in.SourceFingerprint)
	in.TurnHash = strings.TrimSpace(in.TurnHash)
	in.ModelFingerprint = strings.TrimSpace(in.ModelFingerprint)
	if q == nil || !in.VideoID.Valid || in.SourceFingerprint == "" || in.TurnHash == "" || in.ModelFingerprint == "" {
		return ErrInvalidInput
	}
	tenantID, err := q.GetSpeakerIdentityVideoTenant(ctx, in.VideoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return ErrStale
		}
		return err
	}
	current, err := q.GetVoiceMatchTurns(ctx, in.VideoID)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return ErrStale
	}
	if err != nil {
		return err
	}
	if current.SourceFingerprint != in.SourceFingerprint || current.TurnHash != in.TurnHash {
		return ErrStale
	}
	var turns []analysistimeline.Turn
	if err := json.Unmarshal(current.Turns, &turns); err != nil {
		return fmt.Errorf("decode diarized speaker turns: %w", err)
	}
	if err := analysistimeline.Validate(&analysistimeline.Timeline{Turns: turns}); err != nil {
		return fmt.Errorf("validate diarized speaker turns: %w", err)
	}
	labels := map[string]bool{}
	for _, turn := range turns {
		labels[strings.TrimSpace(turn.Speaker)] = true
	}
	embeddingSpeakers := map[string]bool{}
	for _, embedding := range in.Embeddings {
		embedding.Speaker = strings.TrimSpace(embedding.Speaker)
		key := embedding.Speaker
		if embedding.ReferenceID.Valid {
			key += string([]byte{58}) + embedding.ReferenceID.String()
		}
		if len(embedding.Speaker) == 0 || !labels[embedding.Speaker] || embeddingSpeakers[key] || !validEmbedding(embedding) {
			return ErrInvalidInput
		}
		embeddingSpeakers[key] = true
	}
	// Load the gallery before storing this job's enrollment vectors so a reference cannot match itself.
	galleryRows, err := q.ListVoiceReferenceEmbeddings(ctx, &db.ListVoiceReferenceEmbeddingsParams{VideoID: in.VideoID, ModelFingerprint: in.ModelFingerprint})
	if err != nil {
		return err
	}
	gallery := make([]galleryEmbedding, 0, len(galleryRows))
	for _, row := range galleryRows {
		var vector []float64
		if err := json.Unmarshal(row.VectorJson, &vector); err != nil || !validVector(vector) {
			continue
		}
		gallery = append(gallery, galleryEmbedding{profileID: row.ProfileID, personID: row.PersonID, referenceID: row.ReferenceID, recording: row.RecordingKey, curated: row.Curated, vector: vector, sampleCount: int(row.SampleCount), speechSeconds: row.SpeechSeconds})
	}
	targets, err := q.ListVoiceEnrollmentTargets(ctx, &db.ListVoiceEnrollmentTargetsParams{VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash})
	if err != nil {
		return err
	}
	targetReferenceIDs := map[string]bool{}
	for _, target := range targets {
		targetReferenceIDs[target.ReferenceID.String()] = true
		if err := q.ReplaceVoiceReferenceEmbeddings(ctx, &db.ReplaceVoiceReferenceEmbeddingsParams{ReferenceID: target.ReferenceID, ModelFingerprint: in.ModelFingerprint}); err != nil {
			return err
		}
	}
	filteredGallery := gallery[:0]
	for _, seed := range gallery {
		if !targetReferenceIDs[seed.referenceID.String()] {
			filteredGallery = append(filteredGallery, seed)
		}
	}
	gallery = preferCurated(filteredGallery)
	for _, target := range targets {
		for i, embedding := range in.Embeddings {
			isRange := target.SampleEndSeconds != nil || target.SampleStartSeconds > 0
			minSeconds := minimumSpeechSeconds
			if isRange {
				minSeconds = MinimumEnrollmentSpeechSeconds
			}
			if target.Speaker != embedding.Speaker || (embedding.ReferenceID.Valid && embedding.ReferenceID != target.ReferenceID) || (!embedding.ReferenceID.Valid && isRange) || embedding.SampleCount < minimumSamples || embedding.SpeechSeconds < minSeconds {
				continue
			}
			vectorJSON, err := json.Marshal(embedding.Vector)
			if err != nil {
				return err
			}
			if err := q.InsertVoiceReferenceEmbedding(ctx, &db.InsertVoiceReferenceEmbeddingParams{ReferenceID: target.ReferenceID, ModelFingerprint: in.ModelFingerprint, EmbeddingIndex: int32(i), VectorJson: vectorJSON, SampleCount: int32(embedding.SampleCount), SpeechSeconds: embedding.SpeechSeconds}); err != nil {
				return err
			}
		}
	}
	if in.ReferenceOnly {
		return nil
	}
	if err := q.ClearVoiceAutoMatches(ctx, &db.ClearVoiceAutoMatchesParams{VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash}); err != nil {
		return err
	}
	if err := q.ClearSpeakerMatchProposalsForVersion(ctx, &db.ClearSpeakerMatchProposalsForVersionParams{VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash}); err != nil {
		return err
	}
	hosts, err := metadataPersonIDs(ctx, q, in.VideoID)
	if err != nil {
		return err
	}
	showHosts, err := creatorHostPersonIDs(ctx, q, in.VideoID)
	if err != nil {
		return err
	}
	targetEmbeddings := matchingTargetEmbeddings(in.Embeddings)
	manual, err := q.ListVideoSpeakerIdentities(ctx, &db.ListVideoSpeakerIdentitiesParams{VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash})
	if err != nil {
		return err
	}
	mapped := map[string]bool{}
	for _, row := range manual {
		mapped[row.Speaker] = true
	}
	rejectionRows, err := q.ListSpeakerMatchRejectionsForVersion(ctx, &db.ListSpeakerMatchRejectionsForVersionParams{
		VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash,
	})
	if err != nil {
		return err
	}
	rejected := map[string]map[string]bool{}
	for _, row := range rejectionRows {
		if row == nil || !row.PersonID.Valid {
			continue
		}
		if rejected[row.Speaker] == nil {
			rejected[row.Speaker] = map[string]bool{}
		}
		rejected[row.Speaker][row.PersonID.String()] = true
	}
	speakers := make([]string, 0, len(labels))
	for speaker := range labels {
		speakers = append(speakers, speaker)
	}
	sort.Strings(speakers)
	evidence := DecisionEvidence{TotalSpeakers: len(speakers), ScoreThreshold: minimumScore, MarginThreshold: minimumMargin}
	for _, speaker := range speakers {
		embeddings := targetEmbeddings[speaker]
		if mapped[speaker] {
			evidence.add(SpeakerDecision{Speaker: speaker, Reason: "manual_identity"})
			continue
		}
		if len(embeddings) == 0 {
			evidence.add(SpeakerDecision{Speaker: speaker, Reason: "no_usable_target_embedding"})
			continue
		}

		support := make(referenceScores)
		candidates := make([]candidateScore, 0)
		for _, seed := range gallery {
			if seed.sampleCount < minimumSamples || seed.speechSeconds < minimumSpeechSeconds {
				continue
			}
			best := -1.0
			for _, target := range embeddings {
				if target.SampleCount < minimumSamples || target.SpeechSeconds < minimumSpeechSeconds {
					continue
				}
				if score, ok := cosine(seed.vector, target.Vector); ok && score > best {
					best = score
				}
			}
			support.record(seed.profileID, seed.referenceID.String(), best)
			if best >= 0 {
				candidates = append(candidates, candidateScore{profileID: seed.profileID, personID: seed.personID, score: best, rejected: seed.personID.Valid && rejected[speaker][seed.personID.String()]})
			}
		}
		candidates = rankCandidateScores(candidates)
		for i := range candidates {
			candidates[i].support = support.counts(candidates[i].profileID)
		}
		decision := describeDecision(speaker, candidates, hosts)
		match, ok := automaticMatch(candidates, gallery, embeddings, showHosts, &decision)
		visible := make([]candidateScore, 0, len(candidates))
		for _, candidate := range candidates {
			if !candidate.rejected {
				visible = append(visible, candidate)
			}
		}
		if pick := reviewTie(visible, gallery, embeddings); pick > 0 {
			// Only the review proposal changes. The original raw winner
			// remains its runner-up, so the displayed margin is zero.
			preferred := visible[pick]
			copy(visible[1:pick+1], visible[:pick])
			visible[0] = preferred
			decision.CenteredReviewProfileID = visible[0].profileID.String()
		}
		evidence.add(decision)
		if len(visible) > 0 && visible[0].score >= minimumScore {
			top := visible[0]
			topInfo, err := q.GetVoiceMatchPersonReviewInfo(ctx, &db.GetVoiceMatchPersonReviewInfoParams{ProfileID: top.profileID, TenantID: tenantID})
			if err != nil {
				return err
			}
			runnerID := pgtype.UUID{}
			runnerName := ""
			var runnerScore *float64
			margin := 2.0
			if len(visible) > 1 {
				runner := visible[1]
				runnerInfo, err := q.GetVoiceMatchPersonReviewInfo(ctx, &db.GetVoiceMatchPersonReviewInfoParams{ProfileID: runner.profileID, TenantID: tenantID})
				if err != nil {
					return err
				}
				runnerID, runnerName, runnerScore = runnerInfo.ID, runnerInfo.Name, &runner.score
				margin = top.score - runner.score
			}
			for _, competitor := range candidates {
				if competitor.profileID != top.profileID && top.score-competitor.score < margin {
					margin = top.score - competitor.score
				}
			}
			if margin < 0 {
				margin = 0
			}
			snippetJSON, err := json.Marshal(reviewSnippets(turns, speaker))
			if err != nil {
				return err
			}
			speechSeconds := embeddings[0].SpeechSeconds
			if err := q.UpsertSpeakerMatchProposal(ctx, &db.UpsertSpeakerMatchProposalParams{
				VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash,
				Speaker: speaker, PersonID: topInfo.ID, PersonName: topInfo.Name, Score: top.score,
				RunnerUpPersonID: runnerID, RunnerUpName: runnerName, RunnerUpScore: runnerScore,
				Margin: margin, SpeechSeconds: speechSeconds, Snippets: snippetJSON, ModelFingerprint: in.ModelFingerprint,
			}); err != nil {
				return err
			}
		}
		if !ok {
			continue
		}
		evidence.AcceptedMatches++
		if err := q.UpsertVoiceAutoMatch(ctx, &db.UpsertVoiceAutoMatchParams{VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Speaker: speaker, ProfileID: match.profileID, ModelFingerprint: in.ModelFingerprint, Score: match.score, Margin: match.margin}); err != nil {
			return err
		}
	}
	if in.JobID.Valid {
		checkpoint := map[string]json.RawMessage{}
		_ = json.Unmarshal(in.Checkpoint, &checkpoint)
		if checkpoint == nil {
			checkpoint = map[string]json.RawMessage{}
		}
		raw, err := json.Marshal(evidence)
		if err != nil {
			return err
		}
		checkpoint["voice_match"] = raw
		raw, err = json.Marshal(checkpoint)
		if err != nil {
			return err
		}
		affected, err := q.UpdateMLJobProgress(ctx, &db.UpdateMLJobProgressParams{ID: in.JobID, LeaseToken: in.LeaseToken, Checkpoint: raw})
		if err != nil {
			return err
		}
		if affected != 1 {
			return ErrStale
		}
	}
	return nil
}

type galleryEmbedding struct {
	profileID     pgtype.UUID
	personID      pgtype.UUID
	referenceID   pgtype.UUID
	recording     string
	curated       bool
	vector        []float64
	sampleCount   int
	speechSeconds float64
}
type candidateScore struct {
	profileID pgtype.UUID
	personID  pgtype.UUID
	score     float64
	rejected  bool
	support   referenceSupport
}
type selectedMatch struct {
	profileID     pgtype.UUID
	score, margin float64
}

func validEmbedding(e Embedding) bool {
	return e.SampleCount >= 0 && !math.IsNaN(e.SpeechSeconds) && !math.IsInf(e.SpeechSeconds, 0) && e.SpeechSeconds >= 0 && validVector(e.Vector)
}
func validVector(v []float64) bool {
	if len(v) != VectorDimensions {
		return false
	}
	var norm float64
	for _, x := range v {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return false
		}
		norm += x * x
	}
	return norm > 1e-12 && !math.IsInf(norm, 0)
}
func cosine(a, b []float64) (float64, bool) {
	if !validVector(a) || !validVector(b) {
		return 0, false
	}
	var dot, aa, bb float64
	for i := range a {
		dot += a[i] * b[i]
		aa += a[i] * a[i]
		bb += b[i] * b[i]
	}
	score := dot / math.Sqrt(aa*bb)
	return math.Max(-1, math.Min(1, score)), true
}
func rankCandidateScores(scores []candidateScore) []candidateScore {
	byProfile := map[string]candidateScore{}
	for _, candidate := range scores {
		key := candidate.profileID.String()
		if previous, ok := byProfile[key]; !ok || candidate.score > previous.score {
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
	return ranked
}

func chooseMatch(scores []candidateScore) (selectedMatch, bool) {
	ranked := rankCandidateScores(scores)
	var winner *candidateScore
	for i := range ranked {
		if !ranked[i].rejected {
			winner = &ranked[i]
			break
		}
	}
	if winner == nil || winner.score < minimumScore || winner.support.conflicted() {
		return selectedMatch{}, false
	}
	margin := 2.0
	for i := range ranked {
		if ranked[i].profileID == winner.profileID {
			continue
		}
		if candidateMargin := winner.score - ranked[i].score; candidateMargin < margin {
			margin = candidateMargin
		}
	}
	if margin < minimumMargin {
		return selectedMatch{}, false
	}
	return selectedMatch{profileID: winner.profileID, score: winner.score, margin: margin}, true
}

// Metadata is review evidence, never permission to hide a stronger acoustic competitor.
// Score and margin are always measured against the entire eligible gallery.
func preferHostMatch(_ []candidateScore, allScores []candidateScore) (selectedMatch, bool) {
	return chooseMatch(allScores)
}

func scoresForHosts(scores []candidateScore, hosts map[string]bool) []candidateScore {
	if len(hosts) == 0 {
		return nil
	}
	out := make([]candidateScore, 0, len(scores))
	for _, score := range scores {
		if score.personID.Valid && hosts[score.personID.String()] {
			out = append(out, score)
		}
	}
	return out
}

func creatorHostPersonIDs(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (map[string]bool, error) {
	ids, err := q.ListVideoEffectiveHostPersonIDs(ctx, videoID)
	if err != nil {
		return nil, err
	}
	hosts := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id.Valid {
			hosts[id.String()] = true
		}
	}
	return hosts, nil
}

func voiceShowCreator(showCreatorID, publishingCreatorID pgtype.UUID, publishingHasHosts bool) (pgtype.UUID, bool) {
	if showCreatorID.Valid {
		return showCreatorID, true
	}
	if publishingHasHosts && publishingCreatorID.Valid {
		return publishingCreatorID, true
	}
	return pgtype.UUID{}, false
}

func metadataPersonIDs(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (map[string]bool, error) {
	ids, err := creatorHostPersonIDs(ctx, q, videoID)
	if err != nil {
		return nil, err
	}
	if ids == nil {
		ids = map[string]bool{}
	}
	linked, err := q.ListVideoVoiceLinkedPersonIDs(ctx, videoID)
	if err != nil {
		return nil, err
	}
	for _, id := range linked {
		if id.Valid {
			ids[id.String()] = true
		}
	}
	return ids, nil
}
