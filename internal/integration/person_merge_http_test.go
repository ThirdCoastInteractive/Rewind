//go:build integration

package integration

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestPersonMergeHTTPPreviewApplyAndRedirect(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	from, into := uuid.New(), uuid.New()
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO people(id,name,aliases) VALUES($1,'Source Person','{}'),($2,'Kept Person','{}')`, from, into); err != nil {
		t.Fatal(err)
	}
	previous := plugin.Current()
	plugin.Reset()
	t.Cleanup(func() { plugin.Reset(); plugin.Use(previous) })
	sm := auth.NewSessionManager("person-merge-http-fixture-secret")
	cookieRecorder := httptest.NewRecorder()
	login := httptest.NewRequest(http.MethodGet, "http://localhost/people", nil)
	if err := sm.SaveSession(cookieRecorder, login, uuid.NewString(), "fixture", auth.AccessAdmin); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string) (*httptest.ResponseRecorder, echo.Context) {
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://localhost")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		for _, cookie := range cookieRecorder.Result().Cookies() {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		parts := strings.Split(path, "/")
		if len(parts) > 2 && parts[1] == "people" {
			c.SetParamNames("id")
			c.SetParamValues(parts[2])
		}
		return rec, c
	}
	preview, c := request(http.MethodPost, "/people/"+from.String()+"/merge/preview", "target_id="+into.String())
	if err := content.HandlePersonMergePreview(sm, dbc)(c); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(preview.Header().Get("Content-Type"), "text/event-stream") || !strings.Contains(preview.Body.String(), `id="person-merge"`) || !strings.Contains(preview.Body.String(), "Preview:") || !strings.Contains(preview.Body.String(), "Merge into Kept Person") {
		t.Fatalf("preview did not patch the merge panel: headers=%v body=%s", preview.Header(), preview.Body.String())
	}
	apply, c := request(http.MethodPost, "/people/"+from.String()+"/merge/apply", "target_id="+into.String())
	if err := content.HandlePersonMergeApply(sm, dbc)(c); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(apply.Body.String(), "Merge complete") {
		t.Fatalf("apply response missing completion notice: %s", apply.Body.String())
	}
	redirect, c := request(http.MethodGet, "/people/"+from.String(), "")
	if err := content.HandlePersonPage(sm, dbc)(c); err != nil {
		t.Fatal(err)
	}
	if redirect.Code != http.StatusFound || redirect.Header().Get("Location") != "/people/"+into.String() {
		t.Fatalf("merged source redirect = %d %q", redirect.Code, redirect.Header().Get("Location"))
	}
}
