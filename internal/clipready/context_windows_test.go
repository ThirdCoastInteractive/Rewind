package clipready

import (
	"math"
	"testing"

	"thirdcoast.systems/rewind/internal/contextwindow"
)

func TestReadyTranscriptWithZeroWindowsIsNotReady(t *testing.T) {
	cues := []byte(`[{"start":0,"end":100,"text":"hello"}]`)
	missing := contextwindow.Measure(cues, nil, nil)
	ok, cause := applyContextCoverage(true, missing)
	if ok || cause != contextwindow.CauseMissing {
		t.Fatalf("zero windows: ok=%v cause=%q cov=%+v", ok, cause, missing)
	}
	ok, cause = applyContextCoverage(false, missing)
	if ok || cause != "" {
		t.Fatalf("other reason must not use the window cause: ok=%v cause=%q", ok, cause)
	}

	partial := contextwindow.Measure(cues, nil, []contextwindow.Span{{Start: 0, End: 40}})
	ok, cause = applyContextCoverage(true, partial)
	if ok || cause != contextwindow.CausePartial {
		t.Fatalf("partial: ok=%v cause=%q cov=%+v", ok, cause, partial)
	}

	full := contextwindow.Measure(cues, nil, []contextwindow.Span{{Start: 0, End: 95}})
	ok, cause = applyContextCoverage(true, full)
	if !ok || cause != "" {
		t.Fatalf("covered: ok=%v cause=%q cov=%+v", ok, cause, full)
	}
}

func TestContextReadinessWithSkippedIntroAndMiddle(t *testing.T) {
	coverage := []byte(`[[0,15863]]`)
	windows := []contextwindow.Span{{Start: 590, End: 10871.2}, {Start: 11525, End: 15863}}
	skipped := []contextwindow.Span{{Start: 0, End: 590}, {Start: 10997, End: 11525}}
	cov := contextwindow.MeasureExcluding(nil, coverage, windows, skipped)
	if ok, cause := applyContextCoverage(true, cov); !ok || cause != "" || cov.DurationS != 14745 || math.Abs(cov.CoveredS-14619.2) > 1e-6 {
		t.Fatalf("eligible chapter coverage %+v, cause=%q", cov, cause)
	}
	skipped = []contextwindow.Span{{Start: 0, End: 15863}}
	cov = contextwindow.MeasureExcluding(nil, coverage, windows, skipped)
	if ok, cause := applyContextCoverage(true, cov); ok || cause != contextwindow.CauseMissing || cov.Ratio != 0 {
		t.Fatalf("entire timeline skipped %+v, cause=%q", cov, cause)
	}
}
