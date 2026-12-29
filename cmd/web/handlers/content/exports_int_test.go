package content

import (
	"strings"
	"testing"
)

func TestExportsIntRejectsBadInput(t *testing.T) {
	got, err := exportsInt("", 8)
	if err != nil || got != 8 {
		t.Fatalf("empty = %d %v", got, err)
	}
	_, err = exportsInt("nope", 8)
	if err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("bad integer: %v", err)
	}
}
