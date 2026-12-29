package stitch_api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestRegisterStitchShareRoutes(t *testing.T) {
	e := echo.New()
	RegisterStitchShare(e.Group("/api"), nil, nil)
	found := map[string]bool{}
	for _, route := range e.Routes() {
		found[route.Method+" "+route.Path] = true
	}
	for _, want := range []string{
		"GET /api/stitch/projects/:id/share",
		"POST /api/stitch/projects/:id/share",
		"POST /api/stitch/projects/:id/unshare",
	} {
		if !found[want] {
			t.Errorf("missing route %s", want)
		}
	}
}

func TestStitchShareUsernameReadsTheShareFieldOnly(t *testing.T) {
	form := url.Values{"username": {" editor "}, "quality": {"high"}, "action": {"set_settings"}}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	got, err := stitchShareUsername(echo.New().NewContext(req, httptest.NewRecorder()))
	if err != nil {
		t.Fatal(err)
	}
	if got != "editor" {
		t.Fatalf("username = %q", got)
	}
}

func TestStitchShareClientMessageHidesDatabaseFailures(t *testing.T) {
	if got := stitchShareClientMessage(stitch.ErrNotFound, false); got != "You do not have access to sharing for this project." {
		t.Fatalf("access message = %q", got)
	}
	if got := stitchShareClientMessage(errStitchShareOwner, true); got != errStitchShareOwner.Error() {
		t.Fatalf("owner message = %q", got)
	}
	if got := stitchShareClientMessage(&pgconn.PgError{Message: "duplicate"}, true); got != "Sharing could not be updated." {
		t.Fatalf("database message = %q", got)
	}
}
