package voicematch

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
)

// SampleSpan is an exact interval of solo speech measured in source seconds.
type SampleSpan struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

func curatedSeconds(turns []analysistimeline.Turn, speaker string, spans []SampleSpan) (float64, error) {
	return measureSelection(turns, speaker, spans, false)
}

// The encoder joins short, disjoint fragments from one speaker into 3–6s
// samples. It still requires 30 seconds after trimming and consensus.
func measureSelection(turns []analysistimeline.Turn, speaker string, spans []SampleSpan, assemble bool) (float64, error) {
	minSeconds, limit := float64(SpeakerReelMinSeconds), 16
	if assemble {
		minSeconds, limit = 1.75, 24
	}
	if len(spans) == 0 || len(spans) > limit {
		return 0, fmt.Errorf("%w: supply 1 to %d sample_spans", ErrInvalidInput, limit)
	}
	var total float64
	for i, s := range spans {
		d := s.End - s.Start
		if !finiteSeconds(s.Start) || !finiteSeconds(s.End) || s.Start < 0 || d < minSeconds-1e-9 || d > SpeakerReelMaxSeconds+1e-9 || i > 0 && s.Start < spans[i-1].End {
			return 0, fmt.Errorf("%w: sample_spans[%d] must be %g to 8 seconds and follow the previous interval", ErrInvalidInput, i, minSeconds)
		}
		solo := soloEnrollmentSpans(turns, speaker, s.Start, s.End)
		if len(solo) != 1 || solo[0].Start != s.Start || solo[0].End != s.End {
			return 0, fmt.Errorf("%w: sample_spans[%d] must contain only uninterrupted solo speech by %s", ErrInvalidInput, i, speaker)
		}
		total += d
	}
	if assemble && total-0.30*float64(len(spans)) < MinimumEnrollmentSpeechSeconds-1e-9 {
		return 0, fmt.Errorf("%w: include at least 30 seconds after trimming 0.15 seconds per edge", ErrInvalidInput)
	}
	if total < MinimumEnrollmentSpeechSeconds-1e-9 {
		return 0, fmt.Errorf("%w: sample_spans require at least 30 seconds of solo speech", ErrInvalidInput)
	}
	return total, nil
}

func (s *DBStore) enrollCurated(ctx context.Context, in EnrollRequest, snap enrollSnap, person, video pgtype.UUID, speaker string) (EnrollResult, error) {
	if snap.factsFn.Manual == nil || !sameID(snap.factsFn.Manual.PersonID, idString(person)) {
		return EnrollResult{}, ErrIneligible
	}
	profile, err := parseID(snap.voiceprintID)
	if err != nil {
		return EnrollResult{}, ErrNoProfile
	}
	tx, err := s.dbc.Begin(ctx)
	if err != nil {
		return EnrollResult{}, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	current, err := q.LockVoiceEnrollmentContext(ctx, &db.LockVoiceEnrollmentContextParams{VideoID: video, Speaker: speaker, SourceFingerprint: snap.sourceFP, TurnHash: snap.turnHash})
	if missingRow(err) {
		return EnrollResult{}, ErrStale
	}
	if err != nil {
		return EnrollResult{}, err
	}
	if current.PersonID != person || current.TenantID != snap.tenant {
		return EnrollResult{}, ErrStale
	}
	info, err := q.GetCurrentVoiceProfileInfo(ctx, &db.GetCurrentVoiceProfileInfoParams{VideoID: video, Speaker: speaker})
	if missingRow(err) {
		return EnrollResult{}, ErrNoProfile
	}
	if err != nil {
		return EnrollResult{}, err
	}
	if info.PersonID != person || !info.Enabled || (info.Eligibility != "public_figure" && info.Eligibility != "consented") {
		return EnrollResult{}, ErrIneligible
	}
	turns, err := decodeTurns(current.Turns)
	if err != nil {
		return EnrollResult{}, err
	}
	spans := in.SampleSpans
	seconds, err := measureSelection(turns, speaker, spans, in.AssembleFragments)
	if err != nil {
		return EnrollResult{}, err
	}
	snap.samples, snap.seconds = len(spans), seconds
	result := snap.result(StatusWouldEnroll, in.DryRun)
	result.MinimumSpeechSeconds = MinimumEnrollmentSpeechSeconds
	if in.DryRun {
		return result, nil
	}
	actor, err := parseID(in.ActorID)
	if err != nil {
		return EnrollResult{}, ErrActorRequired
	}
	raw, err := json.Marshal(spans)
	if err != nil {
		return EnrollResult{}, err
	}
	ref, err := q.UpsertVoiceProfileReference(ctx, &db.UpsertVoiceProfileReferenceParams{
		ProfileID: profile, VideoID: video, SourceFingerprint: snap.sourceFP, TurnHash: snap.turnHash, Speaker: speaker, ActorID: actor,
		SampleStartSeconds: spans[0].Start, SampleEndSeconds: &spans[len(spans)-1].End, SampleSpans: raw,
	})
	if err != nil {
		return EnrollResult{}, err
	}
	result.ReferenceID = idString(ref)
	result.TranscriptHash = fmt.Sprintf("%x", sha256.Sum256(append([]byte(result.ReferenceID), raw...)))
	if err = q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{
		VideoID: video, Kind: "voice_match", Priority: RunnablePriority, TranscriptHash: result.TranscriptHash,
		ModelDigest: Model, PromptVersion: ReferenceVersion, InputHash: snap.sourceFP + ":" + snap.turnHash,
	}); err != nil {
		return EnrollResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return EnrollResult{}, err
	}
	result.Status = StatusEnrolled
	return result, nil
}
