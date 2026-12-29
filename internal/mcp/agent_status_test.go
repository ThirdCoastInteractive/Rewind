package mcp

import (
	"strings"
	"testing"
)

func TestAgentStatusValidation(t *testing.T) {
	s := func(v string) *string { return &v }
	patch, err := agentStatusPatch(&agentStatusArgs{Name: s(" KC clip editor "), Description: s("Keeps complete beats and host layouts"), CurrentTask: s("Finding the latest KC reactions"), State: s("working")})
	if err != nil || patch["name"] != "KC clip editor" {
		t.Fatalf("valid profile: %v %v", patch, err)
	}
	patch, err = agentStatusPatch(&agentStatusArgs{CurrentTask: s("")})
	if err != nil || len(patch) != 1 || patch["current_task"] != "" {
		t.Fatal("partial clear must preserve omitted fields")
	}
	for _, in := range []*agentStatusArgs{
		{}, {Name: s("")}, {Name: s(strings.Repeat("é", 81))}, {State: s("published")},
		{Description: s("Bearer abcdef")}, {CurrentTask: s("api_key=secret")}, {Name: s("name\nspoofed log")},
		{CurrentTask: s("postgres://user:secret@host/db")}, {Description: s("ghp_123456789abcdef")},
	} {
		if _, err := agentStatusPatch(in); err == nil {
			t.Fatalf("invalid profile accepted: %#v", in)
		}
	}
}
