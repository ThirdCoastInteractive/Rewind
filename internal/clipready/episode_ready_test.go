package clipready

import (
	"testing"
)

func TestCompleteWordTimings(t *testing.T) {
	for _, tc := range []struct {
		name string
		json string
		want bool
	}{
		{"valid speech", `[{"start":0,"end":2,"text":"hello","words":[{"w":"hello","start":0,"end":1}]}]`, true},
		{"missing words", `[{"start":0,"end":2,"text":"hello"}]`, false},
		{"word outside cue", `[{"start":0,"end":1,"text":"hello","words":[{"w":"hello","start":0,"end":2}]}]`, false},
		{"silence only", `[{"start":0,"end":1,"text":"[silence]"}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := completeWordTimings([]byte(tc.json)); got != tc.want {
				t.Fatalf("completeWordTimings()=%v want %v", got, tc.want)
			}
		})
	}
}
