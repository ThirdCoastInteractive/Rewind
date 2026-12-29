package web

import "testing"

func TestAgentWorkersEnabledEnv(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{value: "", want: true},
		{value: "true", want: false},
		{value: "1", want: false},
		{value: "false", want: true},
		{value: "invalid", want: true},
	} {
		t.Setenv("REWIND_DISABLE_AGENT_WORKER", tc.value)
		if got := agentWorkersEnabled(); got != tc.want {
			t.Errorf("REWIND_DISABLE_AGENT_WORKER=%q: got %v, want %v", tc.value, got, tc.want)
		}
	}
}
