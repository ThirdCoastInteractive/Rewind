package stitch

import (
	"math"
	"strings"
	"testing"
)

func TestFaceLookupWindowKeepsTheGridSampleBeforeTheCut(t *testing.T) {
	// A Kino short starts at 13355.5s. The stored sample is at 13355.0s.
	lo, hi := faceLookupWindow(13355.5, 13406.8)
	if lo > 13355 || hi < 13406.8 {
		t.Fatalf("window = %v .. %v", lo, hi)
	}
	if 13355 < lo || 13355 > hi {
		t.Fatal("grid sample 13355 was excluded")
	}
	start, _ := faceLookupWindow(1, 4)
	if start != 0 {
		t.Fatalf("start clamp = %v", start)
	}
}

func TestFaceObservationWindowMatchesFiveSecondIndex(t *testing.T) {
	if faceObservationWindow != 2.5 {
		t.Fatalf("window = %v", faceObservationWindow)
	}
	if !faceObservationCovers(0) || !faceObservationCovers(2.5) {
		t.Fatal("a sample at the midpoint of a five-second index should count")
	}
	if faceObservationCovers(2.51) || faceObservationCovers(math.Inf(1)) {
		t.Fatal("a sample farther than 2.5 seconds is missing evidence")
	}
	failed := visualCoverageNote("failed")
	missing := visualCoverageNote("unchecked")
	if visualCoverageNote("passed") != "" {
		t.Fatal("a pass should not add a note")
	}
	for _, note := range []string{failed, missing} {
		if !strings.Contains(note, "stored face observations") && !strings.Contains(note, "stored face observation") {
			t.Fatalf("note missing stored observations: %s", note)
		}
		if !strings.Contains(note, "does not create observations") {
			t.Fatalf("note missing create phrase: %s", note)
		}
	}
	if !strings.Contains(failed, "framing failure") || strings.Contains(failed, "missing evidence, not a framing") {
		t.Fatalf("framing note = %s", failed)
	}
	if !strings.Contains(missing, "missing evidence") || !strings.Contains(missing, "2.5 seconds") {
		t.Fatalf("missing note = %s", missing)
	}
}

func TestVisualSampleTimesStrideLongAnalyzeSpans(t *testing.T) {
	short := visualSampleTimes(0, 30, true)
	if len(short) < 30 || len(short) > 32 {
		t.Fatalf("short span samples = %d", len(short))
	}
	long := visualSampleTimes(0, 3600, true)
	if len(long) < 180 || len(long) > 182 {
		t.Fatalf("long span samples = %d", len(long))
	}
	if long[0] != 0 || long[len(long)-1] < 3599 {
		t.Fatalf("endpoints = %v .. %v", long[0], long[len(long)-1])
	}
	cached := visualSampleTimes(10, 40, false)
	if len(cached) < 30 || cached[1]-cached[0] != 1 {
		t.Fatalf("cached sampling changed: %v", cached[:3])
	}
	if visualSampleTimes(5, 5, true) != nil {
		t.Fatal("empty span produced samples")
	}
}

func TestLimitVisualSampleTimesKeepsEndpoints(t *testing.T) {
	times := make([]float64, 5000)
	for i := range times {
		times[i] = float64(i)
	}
	got := limitVisualSampleTimes(times)
	if len(got) < 2 || len(got) > 200 {
		t.Fatalf("len %d", len(got))
	}
	if got[0] != 0 || got[len(got)-1] != 4999 {
		t.Fatalf("endpoints %v %v", got[0], got[len(got)-1])
	}
	kept := limitVisualSampleTimes(times[:10])
	if len(kept) != 10 || kept[9] != 9 {
		t.Fatalf("short input changed: %v", kept)
	}
}
