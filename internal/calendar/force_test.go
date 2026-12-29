package calendar

import "testing"

func TestAllowDuplicateForce(t *testing.T) {
	cases := []struct {
		name  string
		actor Actor
		force bool
		want  bool
	}{
		{name: "human+force", actor: Human("henry"), force: true, want: true},
		{name: "agent+force", actor: Agent("clipper"), force: true, want: false},
		{name: "human+no force", actor: Human("henry"), force: false, want: false},
	}
	for _, tc := range cases {
		if got := allowDuplicateForce(tc.actor, tc.force); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
