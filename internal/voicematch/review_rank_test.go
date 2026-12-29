package voicematch

import (
	"math"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestReviewOnlyCentering(t *testing.T) {
	vec := func(angle float64) []float64 {
		v := make([]float64, VectorDimensions)
		v[0], v[1] = math.Cos(angle), math.Sin(angle)
		return v
	}
	var gallery []galleryEmbedding
	var visible []candidateScore
	for i, angle := range []float64{.4, -.41, .9, .91, .92, .93, .94, .95, .96, .97} {
		id := pgtype.UUID{Bytes: [16]byte{byte(i + 1)}, Valid: true}
		gallery = append(gallery, galleryEmbedding{profileID: id, vector: vec(angle), sampleCount: 4, speechSeconds: 20})
		visible = append(visible, candidateScore{profileID: id, score: math.Cos(angle)})
	}
	probes := []Embedding{{Vector: vec(0), SampleCount: 4, SpeechSeconds: 20}}
	check := func(expected int) {
		t.Helper()
		if pick := reviewTie(visible, gallery, probes); pick != expected {
			t.Fatalf("picked index %d, want %d", pick, expected)
		}
		if _, ok := chooseMatch(visible); ok {
			t.Fatal("a review preference cannot remove raw ambiguity")
		}
	}
	check(1)
	// An oft-recorded host must not dominate the gallery mean.
	for i := 0; i < 30; i++ {
		gallery = append(gallery, gallery[1])
	}
	check(1)
	visible[1].support = referenceSupport{total: 3, supporting: 1}
	check(0)
	visible[1].support = referenceSupport{}
	visible[1].rejected = true
	check(0)
	visible[1].rejected = false
	visible[1].score = visible[0].score - .02
	check(0)
	visible[1].score = math.Cos(-.41)
	probes[0].ReferenceID = gallery[0].profileID
	check(0)
	probes[0].ReferenceID = pgtype.UUID{}
	gallery[9].sampleCount = 2
	check(0)
	gallery = gallery[:9]
	check(0)
}
