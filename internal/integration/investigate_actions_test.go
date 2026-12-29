//go:build integration

package integration

import (
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
)

func TestInvestigateScopedActions(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	first, second, flag := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, id := range []string{first, second} {
		if _, err := dbc.Exec(ctx, `INSERT INTO commenters(id,source,author_id,display_name) VALUES($1::uuid,'fixture',$2::text,'Fixture commenter')`, id, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO osint_flags(id,kind,commenter_id) VALUES($1,'raid',$2)`, flag, first); err != nil {
		t.Fatal(err)
	}
	sm := auth.NewSessionManager("investigate-action-test")
	login := httptest.NewRecorder()
	if err := sm.SaveSession(login, httptest.NewRequest("GET", "/", nil), user.String(), "user", auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	e.POST("/api/investigate/commenters/:id/watch", content.HandleInvestigateWatch(sm, dbc))
	e.POST("/api/investigate/commenters/:id/unwatch", content.HandleInvestigateUnwatch(sm, dbc))
	e.POST("/api/investigate/commenters/:id/link", content.HandleInvestigateLinkCommenters(sm, dbc))
	e.POST("/api/investigate/flags/:id/dismiss", content.HandleInvestigateDismissFlag(sm, dbc))
	request := func(path, scope string, values url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(values.Encode())).WithContext(ctx)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Datastar-Request", "true")
		req.Header.Set("X-Rewind-Investigate", scope)
		for _, cookie := range login.Result().Cookies() {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	for _, action := range []string{"watch", "unwatch"} {
		rec := request("/api/investigate/commenters/"+first+"/"+action, "watch", nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "investigate-watch-control-"+first) || strings.Contains(rec.Body.String(), "<html") {
			t.Fatalf("%s replaced whole dossier: %d %s", action, rec.Code, rec.Body.String())
		}
	}
	rec := request("/api/investigate/commenters/"+first+"/watch", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "network-inspector") {
		t.Fatal("Network watch did not patch its inspector", rec.Body.String())
	}
	rec = request("/api/investigate/commenters/"+first+"/link", "link", url.Values{"other_id": {second}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Same actor assertion saved.") {
		t.Fatal("link did not patch initiating control", rec.Body.String())
	}
	rec = request("/api/investigate/flags/"+flag+"/dismiss", "flag", url.Values{"redirect": {"/investigate/commenters/" + first}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "investigate-open-flags") || !strings.Contains(rec.Body.String(), "No open flags") {
		t.Fatal("dismiss did not refresh scoped count/cards", rec.Body.String())
	}
	rec = request("/api/investigate/commenters/"+uuid.NewString()+"/watch", "watch", nil)
	if rec.Code == 200 || rec.Code == 302 {
		t.Fatal("failed write claimed success")
	}
}
