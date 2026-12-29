package voicematch

import (
	"math"

	"github.com/jackc/pgx/v5/pgtype"
)

const (
	reviewTieWidth    = .01
	reviewMinProfiles = 10
)

// reviewTie returns the preferred index in a raw-score-sorted review list.
// The centering vector is estimated from the enrolled gallery only. With a
// small gallery the mean is unstable, so keep the raw order. This ranking
// never changes the raw winner used for automatic decisions.
func reviewTie(visible []candidateScore, gallery []galleryEmbedding, probes []Embedding) int {
	if len(visible) < 2 || visible[1].score < minimumScore || visible[0].score-visible[1].score > reviewTieWidth || len(probes) != 1 {
		return 0
	}
	probe := probes[0]
	if probe.ReferenceID.Valid || probe.SampleCount < minimumSamples || probe.SpeechSeconds < minimumSpeechSeconds || !validVector(probe.Vector) {
		return 0
	}
	center := galleryCenter(gallery)
	if center == nil {
		return 0
	}
	target := center(probe.Vector)
	best := 0
	bestScore := -2.0
	for i, candidate := range visible {
		if candidate.score < minimumScore || visible[0].score-candidate.score > reviewTieWidth {
			break
		}
		if candidate.rejected || i > 0 && candidate.support.conflicted() {
			continue
		}
		for _, seed := range gallery {
			if seed.profileID != candidate.profileID || !usableReference(seed) {
				continue
			}
			score, ok := cosine(target, center(seed.vector))
			if ok && score > bestScore+1e-10 {
				best, bestScore = i, score
			}
		}
	}
	return best
}

func galleryCenter(gallery []galleryEmbedding) func([]float64) []float64 {
	// Give each profile equal weight, even if a host has many recordings.
	sums := make(map[pgtype.UUID][]float64)
	var profiles []pgtype.UUID
	for _, seed := range gallery {
		if !usableReference(seed) {
			continue
		}
		if sums[seed.profileID] == nil {
			sums[seed.profileID] = make([]float64, VectorDimensions)
			profiles = append(profiles, seed.profileID)
		}
		addUnit(sums[seed.profileID], seed.vector)
	}
	if len(profiles) < reviewMinProfiles {
		return nil
	}
	mean := make([]float64, VectorDimensions)
	for _, id := range profiles {
		if !validVector(sums[id]) {
			return nil
		}
		addUnit(mean, sums[id])
	}
	for i := range mean {
		mean[i] /= float64(len(profiles))
	}
	return func(v []float64) []float64 {
		out := make([]float64, VectorDimensions)
		addUnit(out, v)
		for i := range out {
			out[i] -= mean[i]
		}
		return out
	}
}

func usableReference(seed galleryEmbedding) bool {
	return seed.profileID.Valid && seed.sampleCount >= minimumSamples && seed.speechSeconds >= minimumSpeechSeconds && validVector(seed.vector)
}

func addUnit(dst, vector []float64) {
	var norm float64
	for _, x := range vector {
		norm += x * x
	}
	norm = math.Sqrt(norm)
	for i, x := range vector {
		dst[i] += x / norm
	}
}
