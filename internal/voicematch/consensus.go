package voicematch

import "github.com/jackc/pgx/v5/pgtype"

// A curated excerpt supersedes the whole track from that recording. Once
// there are two independent curated sources, use only those for the person.
func preferCurated(gallery []galleryEmbedding) []galleryEmbedding {
	sources := map[pgtype.UUID]map[string]bool{}
	for _, s := range gallery {
		if !s.curated || s.recording == "" || !usableReference(s) {
			continue
		}
		if sources[s.profileID] == nil {
			sources[s.profileID] = map[string]bool{}
		}
		sources[s.profileID][s.recording] = true
	}
	out := gallery[:0]
	for _, s := range gallery {
		c := sources[s.profileID]
		if s.curated || (!c[s.recording] && len(c) < 2) {
			out = append(out, s)
		}
	}
	return out
}

// Compare against the full gallery, including rejected alternatives. Centering
// can veto the raw winner but cannot promote a runner-up into an automatic name.
func lead(probe []float64, id pgtype.UUID, gallery []galleryEmbedding, center func([]float64) []float64) (float64, float64) {
	best, other := -1.0, -1.0
	if center != nil {
		probe = center(probe)
	}
	for _, s := range gallery {
		if !usableReference(s) {
			continue
		}
		v := s.vector
		if center != nil {
			v = center(v)
		}
		score, ok := cosine(probe, v)
		if !ok {
			return -1, 0
		}
		if s.profileID == id {
			best = max(score, best)
		} else {
			other = max(score, other)
		}
	}
	return best, best - other
}

func automaticMatch(ranked []candidateScore, gallery []galleryEmbedding, probes []Embedding, hosts map[string]bool, d *SpeakerDecision) (selectedMatch, bool) {
	standard, ok := chooseMatch(ranked)
	if len(ranked) == 0 || len(probes) != 1 || probes[0].ReferenceID.Valid {
		return standard, ok
	}
	winner, p := ranked[0], probes[0]
	if winner.rejected || winner.support.conflicted() || d.Margin == nil {
		return selectedMatch{}, false
	}
	sources := map[string]bool{}
	curated := false
	for _, s := range gallery {
		if s.profileID != winner.profileID || !usableReference(s) {
			continue
		}
		curated = curated || s.curated
		if score, valid := cosine(p.Vector, s.vector); valid && score >= .90 && s.recording != "" {
			sources[s.recording] = true
		}
	}
	d.IndependentRecordings = len(sources)
	// A mixed track may have a convincing average. Require separate halves
	// of the sampled audio to agree before acting on a long recording.
	strong := len(p.Checks) == 2 && p.SampleCount >= 6 && p.SpeechSeconds >= 24
	if len(p.Checks) > 0 && (!strong || len(ranked) < 2) {
		d.Reason = "insufficient_comparison"
		return selectedMatch{}, false
	}
	for _, check := range p.Checks {
		score, margin := lead(check, winner.profileID, gallery, nil)
		if score < minimumScore || margin < .02 {
			d.Reason = "split_disagreement"
			return selectedMatch{}, false
		}
		d.VerifiedSplits++
		strong = strong && score >= .92
	}
	if curated && (!strong || winner.score < .94 || len(sources) < 2 || p.SampleCount < 10) {
		d.Reason = "insufficient_curated_support"
		return selectedMatch{}, false
	}
	if ok {
		d.AcceptanceRule = "raw_margin"
		return standard, true
	}
	if !strong || len(sources) < 2 || winner.score < .95 || *d.Margin < .04 ||
		(!hosts[winner.personID.String()] && winner.score < .97) {
		return selectedMatch{}, false
	}
	center := galleryCenter(gallery)
	if center == nil {
		return selectedMatch{}, false
	}
	score, margin := lead(p.Vector, winner.profileID, gallery, center)
	if score < .75 || margin < .20 {
		return selectedMatch{}, false
	}
	d.Reason = "accepted"
	d.AcceptanceRule = "cross_recording_consensus"
	return selectedMatch{profileID: winner.profileID, score: winner.score, margin: *d.Margin}, true
}
