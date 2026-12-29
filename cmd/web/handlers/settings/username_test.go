package settings_api

import (
	"testing"
	"net/http/httptest"
	"net/url"
	"github.com/labstack/echo/v4"
)

func TestUsernameFeedbackKeepsAccountSection(t *testing.T) {
	e := echo.New()
	response := httptest.NewRecorder()
	c := e.NewContext(httptest.NewRequest("POST", "/settings/username?section=account", nil), response)
	if err := redirectSettings(c, "err", "Username is already taken"); err != nil { t.Fatal(err) }
	location, err := url.Parse(response.Header().Get("Location"))
	if err != nil { t.Fatal(err) }
	if location.Query().Get("section") != "account" || location.Query().Get("err") != "Username is already taken" { t.Fatal(location.String()) }
}

func TestNormalizeUsername(t *testing.T) {
	name, msg := normalizeUsername("  clipper  ")
	if msg != "" || name != "clipper" {
		t.Fatalf("trim: name=%q msg=%q", name, msg)
	}
	if _, msg := normalizeUsername("   "); msg != "Username cannot be empty" {
		t.Fatalf("empty: %q", msg)
	}
	if _, msg := normalizeUsername("line\nbreak"); msg != "Username cannot contain line breaks" {
		t.Fatalf("break: %q", msg)
	}
	long := stringsRepeat("a", 65)
	if _, msg := normalizeUsername(long); msg != "Username must be 64 characters or fewer" {
		t.Fatalf("long: %q", msg)
	}
	if name, msg := normalizeUsername(stringsRepeat("é", 64)); msg != "" || name == "" {
		t.Fatalf("runes: name=%q msg=%q", name, msg)
	}
}

func stringsRepeat(s string, n int) string {
	out := make([]byte, 0, len(s)*n)
	for i := 0; i < n; i++ {
		out = append(out, s...)
	}
	return string(out)
}
