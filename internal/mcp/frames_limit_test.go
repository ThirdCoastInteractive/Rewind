package mcp

import "testing"

func TestValidateFrameCount(t *testing.T) {
	for _, n := range []int{1, 24, 32} {
		if err := validateFrameCount(n); err != nil {
			t.Fatalf("count %d: %v", n, err)
		}
	}
	for _, n := range []int{0, 33} {
		err := validateFrameCount(n)
		if err == nil {
			t.Fatalf("count %d: expected error", n)
		}
		if err.Error() != "request 1–32 timestamps" {
			t.Fatalf("count %d: %v", n, err)
		}
	}
}
