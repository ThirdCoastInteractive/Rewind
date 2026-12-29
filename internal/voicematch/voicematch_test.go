package voicematch

import (
	"math"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestValidVectorAndCosine(t *testing.T) {
	a := make([]float64, VectorDimensions)
	b := make([]float64, VectorDimensions)
	a[0], b[0], b[1] = 1, 1, 1
	if !validVector(a) {
		t.Fatal("unit vector was rejected")
	}
	if validVector(nil) || validVector(make([]float64, VectorDimensions)) {
		t.Fatal("empty vectors were accepted")
	}
	bad := append([]float64(nil), a...)
	bad[4] = math.NaN()
	if validVector(bad) {
		t.Fatal("non-finite vector was accepted")
	}
	score, ok := cosine(a, b)
	if !ok || math.Abs(score-1/math.Sqrt2) > 1e-12 {
		t.Fatalf("cosine = %v, ok=%v", score, ok)
	}
}

func TestChooseMatchRequiresConservativeUniqueWinner(t *testing.T) {
	first := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	second := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	if _, ok := chooseMatch([]candidateScore{{profileID: first, score: .84}}); ok {
		t.Fatal("below-threshold candidate matched")
	}
	if _, ok := chooseMatch([]candidateScore{{profileID: first, score: .94}, {profileID: second, score: .88}}); ok {
		t.Fatal("ambiguous candidates matched")
	}
	match, ok := chooseMatch([]candidateScore{{profileID: first, score: .91}, {profileID: second, score: .79}})
	if !ok || match.profileID != first || match.score != .91 || math.Abs(match.margin-.12) > 1e-12 {
		t.Fatalf("selected match = %#v, ok=%v", match, ok)
	}
	match, ok = chooseMatch([]candidateScore{{profileID: first, score: .90}, {profileID: first, score: .92}})
	if !ok || match.score != .92 {
		t.Fatalf("same-profile references should collapse to best score: %#v, ok=%v", match, ok)
	}
	if _, ok := chooseMatch([]candidateScore{{profileID: first, score: .93, rejected: true}, {profileID: second, score: .91}}); ok {
		t.Fatal("rejected stronger candidate must remain a margin competitor")
	}
}
