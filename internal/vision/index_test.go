package vision

import (
	"testing"

	"thirdcoast.systems/rewind/internal/deadzone"
)

func TestSampleTimesStayInsideRange(t *testing.T) {
	t.Parallel()
	got := sampleTimes(0, 25, 5, 0, 32)
	want := []float64{0, 5, 10, 15, 20}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
	dense := sampleTimes(0, 25, 1, 0, 32)
	if len(dense) != 25 || dense[0] != 0 || dense[24] != 24 {
		t.Fatalf("%v", dense)
	}
	if leftover := sampleTimes(0, 25, 5, 5, 32); leftover != nil {
		t.Fatalf("expected no leftover samples: %v", leftover)
	}
}

func TestPlanSampleBatchSkipsIntroAndKeepsGrid(t *testing.T) {
	t.Parallel()
	intro := []deadzone.Span{{Start: 0, End: 32}}
	base, times, kept, done := planSampleBatch(0, 100, 5, 0, 32, intro)
	if done || base != 7 || len(times) == 0 || times[0] != 35 || len(kept) != len(times) || kept[0] != 0 {
		t.Fatalf("base=%d times=%v kept=%v done=%v", base, times, kept, done)
	}
	base, times, kept, done = planSampleBatch(0, 25, 5, 0, 32, nil)
	want := sampleTimes(0, 25, 5, 0, 32)
	if done || base != 0 || len(times) != len(want) || len(kept) != len(want) {
		t.Fatalf("base=%d times=%v kept=%v done=%v", base, times, kept, done)
	}
	base, times, kept, done = planSampleBatch(0, 30, 5, 0, 32, []deadzone.Span{{Start: 0, End: 100}})
	if !done || base != 6 || times != nil || kept != nil {
		t.Fatalf("base=%d times=%v kept=%v done=%v", base, times, kept, done)
	}
	base, times, kept, done = planSampleBatch(0, 100, 5, 0, 8, []deadzone.Span{{Start: 10, End: 25}})
	if done || base != 0 || len(times) != 8 {
		t.Fatalf("base=%d times=%v done=%v", base, times, done)
	}
	if len(kept) != 5 || kept[0] != 0 || kept[len(kept)-1] != 7 {
		t.Fatalf("kept=%v times=%v", kept, times)
	}
}
