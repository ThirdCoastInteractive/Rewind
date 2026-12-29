package encode

import (
	"testing"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestBindOnlyExactUniqueLegacyTimings(t *testing.T) {
	opt := censor.Options{Enabled: true, Extra: "fuck"}
	cues, err := censor.LoadRich([]byte(`[{"start":5,"end":7,"text":"oh fuck","words":[{"w":"oh","start":5,"end":5.2},{"w":"fuck","start":5.2,"end":5.6}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	native := censor.WordHits(cues, opt)
	if len(native) != 1 {
		t.Fatal(native)
	}
	measured := native[0]
	measured.Start, measured.End, measured.SourceMeasured = 5.8, 6.1, true
	for _, tc := range []struct {
		at   float64
		hits []censor.Hit
		want bool
	}{
		{5.2, native, true}, {5.18, native, false}, {5.2, append(native, native...), false},
	} {
		words := []FailedWord{{VideoID: "video", Word: "fuck", SourceTime: tc.at}}
		bindOriginalTimings(words, tc.hits)
		if confirmedTimings(words, []censor.Hit{measured}) != tc.want {
			t.Errorf("case %+v", tc)
		}
	}
}
