package transcription

import (
	"math"
	"testing"
)

func TestExplicitEmptyRangeMarkerCountsAsCovered(t *testing.T) {
	frac, ok := TranscribedFraction(100, []byte(`[[10,40,"empty"]]`), []byte(`[]`))
	if !ok || math.Abs(frac-0.3) > 1e-9 {
		t.Fatalf("tagged span frac=%v ok=%v", frac, ok)
	}
	frac, ok = TranscribedFraction(100, []byte(`[{"empty":[10,40]}]`), nil)
	if !ok || math.Abs(frac-0.3) > 1e-9 {
		t.Fatalf("object marker frac=%v ok=%v", frac, ok)
	}
	frac, ok = TranscribedFraction(100, []byte(`{"empty":[[0,30]]}`), nil)
	if !ok || math.Abs(frac-0.3) > 1e-9 {
		t.Fatalf("document marker frac=%v ok=%v", frac, ok)
	}
	frac, ok = TranscribedFraction(100, []byte(`[[0,10],{"empty":[10,40]}]`), nil)
	if !ok || math.Abs(frac-0.4) > 1e-9 {
		t.Fatalf("mixed marker frac=%v ok=%v", frac, ok)
	}
	if AllowsSuccess(100, []byte(`[{"empty":[0,10]}]`), nil, "") {
		t.Fatal("short empty marker allowed the file")
	}
	if !AllowsSuccess(100, []byte(`[{"empty":[0,100]}]`), nil, "") {
		t.Fatal("full empty marker was not covered")
	}
	if _, ok := TranscribedFraction(100, []byte(`{"language":"en"}`), nil); ok {
		t.Fatal("unknown coverage was measured")
	}
	if _, ok := TranscribedFraction(100, nil, []byte(`[]`)); ok {
		t.Fatal("missing coverage was measured")
	}
}
