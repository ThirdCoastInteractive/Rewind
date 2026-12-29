package speakeridentity

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
)

// ValidVoiceEligibility accepts a declared eligibility, reuse of an existing
// profile (empty), or skipping enrollment for this save only.
func ValidVoiceEligibility(value string) bool {
	switch value {
	case "", "skip", "public_figure", "consented":
		return true
	}
	return false
}

// autoEnrollVoice runs inside the transaction that saves a confirmed person.
// References remain pending until the worker validates their acoustic quality.
// Display names without a person and automatic match proposals never enter here.
func autoEnrollVoice(ctx context.Context, q *db.Queries, in SaveInput, turns []analysistimeline.Turn) error {
	if in.VoiceEligibility == "skip" {
		return nil
	}
	if !ValidVoiceEligibility(in.VoiceEligibility) {
		return ErrInvalidInput
	}
	if !in.PersonID.Valid || !hasEnrollmentSpeech(turns, in.Speaker) {
		return nil
	}
	info, err := q.GetCurrentVoiceProfileInfo(ctx, &db.GetCurrentVoiceProfileInfoParams{VideoID: in.VideoID, Speaker: in.Speaker})
	eligibility := in.VoiceEligibility
	if err == nil {
		if !info.Enabled {
			return nil
		}
		eligibility = info.Eligibility
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if eligibility == "" {
		// Establish eligibility once; subsequent confirmed labels reuse it.
		return nil
	}
	targets, err := q.ListVoiceEnrollmentTargets(ctx, &db.ListVoiceEnrollmentTargetsParams{VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash})
	if err != nil {
		return err
	}
	for _, target := range targets {
		if target.Speaker == in.Speaker {
			// Preserve curated ranges and avoid requeueing on cosmetic edits.
			return nil
		}
	}
	tenant, err := q.GetSpeakerIdentityVideoTenant(ctx, in.VideoID)
	if err != nil {
		return err
	}
	profile, err := q.UpsertVoiceProfile(ctx, &db.UpsertVoiceProfileParams{TenantID: tenant, PersonID: in.PersonID, Eligibility: eligibility, ActorID: in.ActorID})
	if err != nil || !profile.Enabled {
		return err
	}
	if _, err = q.UpsertVoiceProfileReference(ctx, &db.UpsertVoiceProfileReferenceParams{ProfileID: profile.ID, VideoID: in.VideoID, SourceFingerprint: in.SourceFingerprint, TurnHash: in.TurnHash, Speaker: in.Speaker, ActorID: in.ActorID, SampleSpans: []byte("[]")}); err != nil {
		return err
	}
	// Use a reference-specific key so enrollment during an active match gets a
	// durable follow-up instead of being swallowed by that job's uniqueness key.
	return q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{
		VideoID: in.VideoID, Kind: "voice_match", Priority: 100,
		ModelDigest: "resemblyzer", PromptVersion: "voice-match-v3",
		TranscriptHash: "enroll:" + in.PersonID.String() + ":" + in.Speaker,
		InputHash:      in.SourceFingerprint + ":" + in.TurnHash,
	})
}

// Count exclusive speech, merging duplicate turns and excluding crosstalk.
// Acoustic extraction still applies its own silence and consistency checks.
func hasEnrollmentSpeech(turns []analysistimeline.Turn, speaker string) bool {
	type edge struct {
		time      float64
		own, peer int
	}
	var edges []edge
	for _, turn := range turns {
		if math.IsNaN(turn.Start) || math.IsNaN(turn.End) || math.IsInf(turn.Start, 0) || math.IsInf(turn.End, 0) || turn.Start < 0 || turn.End <= turn.Start {
			continue
		}
		if strings.TrimSpace(turn.Speaker) == speaker {
			edges = append(edges, edge{turn.Start, 1, 0}, edge{turn.End, -1, 0})
		} else {
			edges = append(edges, edge{turn.Start, 0, 1}, edge{turn.End, 0, -1})
		}
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i].time < edges[j].time })
	var own, peer int
	var previous, seconds float64
	for _, e := range edges {
		if own > 0 && peer == 0 {
			seconds += e.time - previous
		}
		own += e.own
		peer += e.peer
		previous = e.time
	}
	return seconds >= 30
}
