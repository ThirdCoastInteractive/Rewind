package voicematch

import "github.com/jackc/pgx/v5/pgtype"

// Multiple embeddings of one reference are one vote. Keep every competitor's
// original peak score for the global margin and for review, even on conflict.
type referenceScores map[pgtype.UUID]map[string]float64

func (s referenceScores) record(profile pgtype.UUID, reference string, score float64) {
	if s[profile] == nil {
		s[profile] = make(map[string]float64)
	}
	if old, ok := s[profile][reference]; !ok || score > old {
		s[profile][reference] = score
	}
}

type referenceSupport struct{ total, supporting int }

func (s referenceScores) counts(profile pgtype.UUID) referenceSupport {
	refs := s[profile]
	support := referenceSupport{total: len(refs)}
	for _, score := range refs {
		if score >= minimumScore {
			support.supporting++
		}
	}
	return support
}

// A lone close reference among several can be a mislabeled recording.
// Preserve single-reference enrollment and require corroboration when possible.
func (s referenceSupport) conflicted() bool { return s.total > 1 && s.supporting < 2 }
