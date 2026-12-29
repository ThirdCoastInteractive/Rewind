package content

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestPersonShowAddRejectsCrossSiteBeforeWrite(t *testing.T) {
	previous := plugin.Current()
	plugin.Reset()
	t.Cleanup(func() { plugin.Reset(); plugin.Use(previous) })
	sm := auth.NewSessionManager("person-show-fixture-secret")
	login := httptest.NewRequest(http.MethodGet, "http://localhost:9115/people", nil)
	cookie := httptest.NewRecorder()
	if err := sm.SaveSession(cookie, login, "11111111-1111-1111-1111-111111111111", "fixture", auth.AccessAdmin); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://localhost:9115/people/11111111-1111-1111-1111-111111111111/shows", strings.NewReader("new_show_name=The+Show&role=guest"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://other.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	for _, c := range cookie.Result().Cookies() {
		req.AddCookie(c)
	}
	c := echo.New().NewContext(req, httptest.NewRecorder())
	err := HandlePersonShowAdd(sm, nil)(c)
	if result, ok := err.(*echo.HTTPError); !ok || result.Code != http.StatusForbidden {
		t.Fatalf("cross-site mutation reached database: %v", err)
	}
}
