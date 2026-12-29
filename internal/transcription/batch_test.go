package transcription

import "testing"

func TestPlanCaptionBatchAvoidsCoveredRanges(t *testing.T) {
	plans := PlanCaptionBatch([][2]float64{{0, 10}, {20, 30}}, 50, 10, 4)
	want := [][2]float64{{10, 20}, {30, 40}, {40, 50}}
	if len(plans) != len(want) {
		t.Fatalf("got %d plans, want %d: %#v", len(plans), len(want), plans)
	}
	for i, p := range plans {
		if p.Start != want[i][0] || p.End != want[i][1] {
			t.Fatalf("plan %d = [%.0f, %.0f], want %#v", i, p.Start, p.End, want[i])
		}
	}
}

func TestCoverageProgressUsesCurrentSliceSizeAndCountsGaps(t *testing.T) {
	covered, done, total, percent := CoverageProgress([][2]float64{{0, 300}, {300, 600}, {600, 900}, {1200, 1800}}, 3600, 900)
	if covered != 1500 || done != 1 || total != 4 || percent < 41.66 || percent > 41.67 {
		t.Fatalf("progress = covered %.0f, slices %d/%d, %.2f%%", covered, done, total, percent)
	}
}
