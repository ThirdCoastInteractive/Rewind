package content

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestAppearanceRequestRequiresExplicitScopeChoices(t *testing.T) {
	show := "77dd420f-36ba-4a80-84d6-3cda5047ffae"
	if _, err := appearanceRequest(url.Values{"show_id": {show}}); err == nil {
		t.Fatal("unchecked existing/new choices accepted")
	}
	req, err := appearanceRequest(url.Values{"show_id": {show}, "auto_new": {"true"}})
	if err != nil || !req.AutoNew || req.ScanExisting || req.MaxVideos != 20 {
		t.Fatalf("automatic-new opt-in changed existing work: %+v %v", req, err)
	}
	req, err = appearanceRequest(url.Values{"show_id": {show}, "scan_existing": {"true"}, "max_videos": {"1"}})
	if err != nil || req.AutoNew || !req.ScanExisting || req.MaxVideos != 1 {
		t.Fatalf("bounded existing scope: %+v %v", req, err)
	}
	for _, v := range []url.Values{{"auto_new": {"true"}}, {"show_id": {show}, "scan_existing": {"true"}, "max_videos": {"101"}}, {"show_id": {show}, "auto_new": {"yes"}}} {
		if _, err := appearanceRequest(v); err == nil {
			t.Fatalf("invalid scope accepted: %+v", v)
		}
	}
}
func TestAppearanceReturnURLStaysOnPeople(t *testing.T) {
	if got := appearanceReturnURL("/people?q=PPP&page=2", ""); got != "/people?q=PPP&page=2" {
		t.Fatal(got)
	}
	for _, raw := range []string{"https://example.com/", "//example.com/people", "/jobs", "/people/../../jobs"} {
		if got := appearanceReturnURL(raw, ""); got != "/people" {
			t.Fatalf("unsafe return %q became %q", raw, got)
		}
	}
}
func TestAppearanceMutationRejectsCrossSiteBeforeService(t *testing.T) {
	previous := plugin.Current()
	plugin.Reset()
	t.Cleanup(func() { plugin.Reset(); plugin.Use(previous) })
	sm := auth.NewSessionManager("people-appearance-fixture-secret")
	login := httptest.NewRequest(http.MethodGet, "http://localhost:9115/people", nil)
	cookie := httptest.NewRecorder()
	if err := sm.SaveSession(cookie, login, "11111111-1111-1111-1111-111111111111", "fixture", auth.AccessAdmin); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://localhost:9115/people/appearances", strings.NewReader("show_id=fixture"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://other.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	for _, c := range cookie.Result().Cookies() {
		req.AddCookie(c)
	}
	c := echo.New().NewContext(req, httptest.NewRecorder())
	err := HandlePeopleAppearanceStart(sm, nil)(c)
	httpErr, ok := err.(*echo.HTTPError)
	if !ok || httpErr.Code != http.StatusForbidden {
		t.Fatalf("cross-site request reached scope service: %v", err)
	}
}
func TestAppearanceFinderPreviewAndCampaignRender(t *testing.T) {
	var b bytes.Buffer
	view := templates.AppearanceFinder{Shows: []templates.AppearanceShow{{ID: "show", Name: "Kino Casino"}}, SelectedShowID: "show", ReturnURL: "/people?q=PPP", AutoNew: true, Previewed: true, MaxVideos: 20}
	if err := templates.PeopleAppearancePreviewPage(view, "fixture").Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`Kino Casino`, `Existing episodes will stay unchanged.`, `Only episodes added after enabling this rule`, `<form method="POST" action="/people/appearances"`, `name="auto_new" value="true"`, `name="show_id" value="show"`, `Start matching`, `value="/people?q=PPP"`} {
		if !strings.Contains(b.String(), want) {
			t.Fatalf("missing %s", want)
		}
	}
	for _, unwanted := range []string{`formmethod=`, `formaction=`, `method="GET" action="/people/appearances/preview"`, `name="scan_existing" value="true"`} {
		if strings.Contains(b.String(), unwanted) {
			t.Fatalf("confirmation did not freeze the previewed POST scope: %s", unwanted)
		}
	}
	b.Reset()
	view.Previewed = false
	if err := templates.PeopleAppearanceFinder(view).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `<form method="GET" action="/people/appearances/preview"`) || strings.Contains(b.String(), `Start matching`) {
		t.Fatal("initial scope form must preview with GET before showing Start")
	}
	b.Reset()
	status := templates.AppearanceCampaign{ID: "scope", ShowName: "Kino Casino", State: "active", AutoNew: true, Selected: 1, Running: 1, Version: "version"}
	if err := templates.PeopleAppearanceCampaign(status, "/people").Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`/scope/pause`, `/scope/cancel`, `version=version`, `document.hidden`, `0 of 1 matched`} {
		if !strings.Contains(b.String(), want) {
			t.Fatalf("missing campaign control %s", want)
		}
	}
}
