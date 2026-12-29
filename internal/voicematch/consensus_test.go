package voicematch

import (
	"math"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestAutomaticVoiceConsensus(t *testing.T) {
	id := func(n byte) pgtype.UUID { return pgtype.UUID{Valid: true, Bytes: [16]byte{n}} }
	vec := func(n int, score float64) []float64 {
		v := make([]float64, VectorDimensions)
		v[0] = score
		v[n] = math.Sqrt(1 - score*score)
		return v
	}
	top := id(1)
	var g []galleryEmbedding
	for i := 1; i <= 10; i++ {
		v := vec(1, .85)
		if i == 1 {
			v = vec(i, .96)
		} else if i == 2 {
			v = vec(i, .90)
		}
		g = append(g, galleryEmbedding{profileID: id(byte(i)), recording: "first", sampleCount: 5, speechSeconds: 22, vector: v})
	}
	another := g[0]
	another.recording = "second"
	g = append(g, another)
	p := Embedding{SampleCount: 12, SpeechSeconds: 54, Vector: vec(1, 1)}
	p.Checks = [][]float64{p.Vector, p.Vector}
	candidates := []candidateScore{{profileID: top, personID: top, score: .96}, {profileID: id(2), personID: id(2), score: .90}}
	check := func(want bool) {
		t.Helper()
		hosts := map[string]bool{top.String(): true}
		d := describeDecision("speaker_0", candidates, hosts)
		m, ok := automaticMatch(candidates, g, []Embedding{p}, hosts, &d)
		if ok != want || (ok && (m.profileID != top || d.AcceptanceRule != "cross_recording_consensus" || math.Abs(m.margin-.06) > 1e-6)) {
			t.Fatalf("match=%+v accepted=%t evidence=%+v", m, ok, d)
		}
	}
	check(true)
	g[10].recording = "first"
	check(false)
	g[10].recording = "second"
	candidates[0].rejected = true
	check(false)
	candidates[0].rejected = false
	p.Checks[1] = g[1].vector
	check(false)
	p.Checks = nil
	check(false)
}

func TestCuratedSourcesDisplaceMixedTracks(t *testing.T) {
	v := make([]float64, VectorDimensions)
	v[0] = 1
	a := galleryEmbedding{profileID: pgtype.UUID{Valid: true}, vector: v, sampleCount: 8, speechSeconds: 35, recording: "a"}
	b, c := a, a
	b.curated = true
	c.recording = "b"
	if got := preferCurated([]galleryEmbedding{a, b, c}); len(got) != 2 || !got[0].curated || got[1].recording != "b" {
		t.Fatal("one curated recording should replace only its full-track reference")
	}
	c.curated = true
	a.recording = "third"
	if got := preferCurated([]galleryEmbedding{a, b, c}); len(got) != 2 || !got[0].curated || !got[1].curated {
		t.Fatal("two curated sources should supersede mixed tracks")
	}
}
