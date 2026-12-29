package analysistimeline

import "testing"

func TestUsableIntervalRejectsZeroLengthCue(t *testing.T) {
	if !UsableInterval(0, 1.5) {
		t.Fatal("positive interval rejected")
	}
	for _, pair := range [][2]float64{{2, 2}, {3, 1}, {-1, 2}} {
		if UsableInterval(pair[0], pair[1]) {
			t.Fatalf("accepted %v", pair)
		}
	}
}
