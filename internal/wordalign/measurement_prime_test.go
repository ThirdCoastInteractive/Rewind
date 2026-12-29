package wordalign

import (
	"context"
	"testing"

	"thirdcoast.systems/rewind/internal/alignment"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestPrimePlaybackRequiresBothWindowsAndPreservesCache(t *testing.T) {
	s := &SourceMeasurements{directory: t.TempDir(), path: "sample", lang: "en"}
	start, end, score := 1.2, 1.4, .95
	cues := []censor.RichCue{{Start: 1, End: 3, Text: "fuck", Words: []censor.RichWord{{Text: "fuck", Start: &start, End: &end}}}}
	w := alignment.Word{Text: "fuck", StartUS: 1300000, EndUS: 1480000, Score: &score}
	m := windowMeasurements{120000: {w}}
	ctx := context.Background()
	prime := func(want string) {
		t.Helper()
		state, err := s.PrimePlayback(ctx, cues, 0, censorOn(), m)
		if err != nil || state != want {
			t.Fatalf("prime %s: %s %v", want, state, err)
		}
	}
	prime("unconfirmed")
	m[500000] = []alignment.Word{w}
	prime("confirmed")
	delete(m, 120000)
	prime("cached")
	got, pending, err := s.Apply(ctx, cues, 0, censorOn(), false)
	if err != nil || pending || !got.Words[0].SourceMeasured || *got.Words[0].Start != 1.3 || *cues[0].Words[0].Start != 1.2 {
		t.Fatalf("cache read: %+v, pending %v, err %v", got, pending, err)
	}
}
