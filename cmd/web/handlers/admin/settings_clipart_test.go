package admin

import (
	"strings"
	"testing"
)

func TestClipartSettingsURLStaysOnTheClipartSection(t *testing.T) {
	const secret = "clipart-password-value"
	got := clipartSettingsURL("FreeSVG connected. Expiry was not in the token.", "")
	if !strings.Contains(got, "section=clipart") || strings.Contains(got, secret) || strings.Contains(strings.ToLower(got), "password") {
		t.Fatal(got)
	}
	if strings.Contains(clipartSettingsURL("", publicClipartError(errContains(secret), secret)), secret) {
		t.Fatal("redirect kept the sign-in secret")
	}
}

type errContains string

func (e errContains) Error() string { return "rejected " + string(e) }

func TestPublicClipartErrorStripsTheSecret(t *testing.T) {
	const secret = "clipart-password-value"
	got := publicClipartError(errContains(secret), secret)
	if strings.Contains(got, secret) || got == "" {
		t.Fatalf("message %q", got)
	}
	if publicClipartError(errContains(secret), secret) == secret {
		t.Fatal("secret returned as the message")
	}
	if publicClipartError(errContains(""), "   ") == "" {
		t.Fatal("empty secret input erased a real error")
	}
}
