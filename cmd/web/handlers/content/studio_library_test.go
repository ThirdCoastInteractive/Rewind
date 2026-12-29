package content

import "testing"

func TestStudioPageBounds(t *testing.T) {
	for raw, want := range map[string]int{"": 1, "bad": 1, "-4": 1, "0": 1, "2": 2, "1000001": 1000000, "99999999999999999999999": 1} {
		if got := studioPage(raw); got != want {
			t.Errorf("studioPage(%q)=%d want %d", raw, got, want)
		}
	}
}
