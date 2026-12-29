package admin

import (
	"github.com/labstack/echo/v4"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"time"
)

func TestYouTubeOAuthStateAndConfiguredOrigin(t *testing.T) {
	t.Setenv("SESSION_SECRET", "oauth-state-fixture")
	t.Setenv("BASE_URL", "https://rewind.example")
	now := time.Unix(1800000000, 0)
	account := "11111111-1111-4111-8111-111111111111"
	sm := auth.NewSessionManager("oauth-state-fixture")
	state, err := newYouTubeState(account, "admin-1", now)
	if err != nil {
		t.Fatal(err)
	}
	contextFor := func(value, user string, level auth.AccessLevel, cookie bool) (echo.Context, *httptest.ResponseRecorder) {
		request := httptest.NewRequest("GET", "http://attacker.example/admin/youtube/callback?state="+url.QueryEscape(value), nil)
		request.Header.Set("X-Forwarded-Proto", "http")
		login := httptest.NewRecorder()
		if err := sm.SaveSession(login, request, user, "fixture", level); err != nil {
			t.Fatal(err)
		}
		for _, saved := range login.Result().Cookies() {
			request.AddCookie(saved)
		}
		if cookie {
			request.AddCookie(&http.Cookie{Name: youtubeStateCookie, Value: value})
		}
		rec := httptest.NewRecorder()
		return echo.New().NewContext(request, rec), rec
	}
	valid, _ := contextFor(state, "admin-1", auth.AccessAdmin, true)
	if got := youtubeRedirectURI(valid); got != "https://rewind.example/admin/youtube/callback" {
		t.Fatal(got)
	}
	if got, err := validateYouTubeState(valid, sm, now); err != nil || got != account {
		t.Fatalf("valid state %q %v", got, err)
	}
	for _, test := range []struct {
		name, value, user string
		level             auth.AccessLevel
		cookie            bool
		at                time.Time
	}{
		{"no browser cookie", state, "admin-1", auth.AccessAdmin, false, now},
		{"other admin", state, "admin-2", auth.AccessAdmin, true, now},
		{"non-admin", state, "admin-1", auth.AccessUser, true, now},
		{"forged", state + "x", "admin-1", auth.AccessAdmin, true, now},
		{"expired", state, "admin-1", auth.AccessAdmin, true, now.Add(youtubeStateTTL)},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, _ := contextFor(test.value, test.user, test.level, test.cookie)
			if _, err := validateYouTubeState(c, sm, test.at); err == nil {
				t.Fatal("invalid state accepted")
			}
		})
	}
	forged, rec := contextFor(state+"x", "admin-1", auth.AccessAdmin, true)
	if err := HandleAdminYouTubeCallback(sm, nil)(forged); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 403 {
		t.Fatalf("forged callback status %d", rec.Code)
	}
	nonadmin, rec := contextFor(state, "admin-1", auth.AccessUser, true)
	if err := HandleAdminYouTubeConnect(sm, nil)(nonadmin); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 403 {
		t.Fatalf("nonadmin connect status %d", rec.Code)
	}
	setYouTubeStateCookie(valid, state, now)
	cookie := valid.Response().Header().Get("Set-Cookie")
	if !strings.Contains(cookie, "Path=/admin/youtube") || !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "Secure") || !strings.Contains(cookie, "Max-Age=600") {
		t.Fatalf("unsafe OAuth cookie %s", cookie)
	}
}
