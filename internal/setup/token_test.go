package setup

import "testing"

func TestMatchToken(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if !MatchToken(token, "  "+token+"  ") {
		t.Fatal("expected trimmed token to match")
	}
	if MatchToken(token, token[:len(token)-1]+"0") {
		t.Fatal("expected a different token to fail")
	}
	if MatchToken("", token) || MatchToken(token, "") {
		t.Fatal("expected an empty token to fail")
	}
}
