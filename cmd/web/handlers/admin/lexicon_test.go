package admin

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

func TestChangeCensorLexiconMatchesExportKeys(t *testing.T) {
	patch, message, err := changeCensorLexicon(runtimecfg.Defaults(), "remove", "shit")
	if err != nil {
		t.Fatal(err)
	}
	if patch["censor.allow"] != "shit" || patch["censor.extra"] != "" || !strings.Contains(message, "Removed shit") {
		t.Fatalf("remove patch=%v message=%s", patch, message)
	}
	if _, ok := patch["censor.enabled"]; ok {
		t.Fatal("lexicon patch must only be the extra and allow strings exports read")
	}

	withExtra := runtimecfg.Defaults()
	withExtra["censor.extra"] = "yeet"
	patch, message, err = changeCensorLexicon(withExtra, "remove", "yeet")
	if err != nil || patch["censor.extra"] != "" || !strings.Contains(message, "Removed yeet") {
		t.Fatalf("drop added word patch=%v message=%s err=%v", patch, message, err)
	}

	patch, message, err = changeCensorLexicon(runtimecfg.Defaults(), "add", "yeet")
	if err != nil || patch["censor.extra"] != "yeet" || !strings.Contains(message, "Added yeet") || !strings.Contains(message, "Later exports use the updated list") {
		t.Fatalf("add patch=%v message=%s err=%v", patch, message, err)
	}

	removed := runtimecfg.Defaults()
	removed["censor.allow"] = "shit"
	patch, message, err = changeCensorLexicon(removed, "add", "Shit")
	if err != nil || patch["censor.allow"] != "" || !strings.Contains(message, "Put Shit back") {
		t.Fatalf("restore patch=%v message=%s err=%v", patch, message, err)
	}

	if _, _, err = changeCensorLexicon(runtimecfg.Defaults(), "remove", "yeet"); err == nil || !strings.Contains(err.Error(), "not on the filter") {
		t.Fatal(err)
	}
	if _, _, err = changeCensorLexicon(runtimecfg.Defaults(), "add", "a"); err == nil || !strings.Contains(err.Error(), "too short") {
		t.Fatal(err)
	}
	if _, _, err = changeCensorLexicon(runtimecfg.Defaults(), "", ""); err == nil {
		t.Fatal("empty edit saved")
	}
}

func TestLexiconSectionOmitsWordsUntilOpen(t *testing.T) {
	var reads int
	templates.SetCensorLexiconLoader(func(context.Context) (runtimecfg.Snapshot, error) {
		reads++
		values := runtimecfg.Defaults()
		values["censor.extra"] = "yeet"
		values["censor.allow"] = "shit"
		return values, nil
	})
	t.Cleanup(func() { templates.SetCensorLexiconLoader(nil) })

	closed := renderLexicon(t, "agent")
	if reads != 0 {
		t.Fatalf("closed section queried the lexicon %d times", reads)
	}
	for _, unwanted := range []string{"shit", "yeet", "fuck", "window.confirm", "fetch("} {
		if strings.Contains(closed, unwanted) {
			t.Fatalf("closed section contains %s", unwanted)
		}
	}
	for _, need := range []string{
		`id="settings-lexicon"`,
		`data-section-panel="lexicon"`,
		`data-section-lazy="lexicon"`,
		`id="censor-word-list"`,
		`/admin/settings/lexicon`,
		`filterSignals:{include:/^$/}`,
		"The word list loads when this section is open.",
	} {
		if !strings.Contains(closed, need) {
			t.Fatalf("closed section missing %s", need)
		}
	}

	open := renderLexicon(t, "lexicon")
	if reads != 1 {
		t.Fatalf("open section reads=%d", reads)
	}
	if strings.Contains(open, `data-section-lazy="lexicon"`) {
		t.Fatal("open section fetches the list again")
	}
	for _, need := range []string{
		"shit",
		"yeet",
		"fuck",
		">off</span>",
		"Moderate words and abbreviations",
		`action="/admin/settings/lexicon"`,
		`value="add"`,
		`value="remove"`,
		`filterSignals:{include:/^$/}`,
		`id="censor-word-list"`,
		"built-in word stays",
	} {
		if !strings.Contains(open, need) {
			t.Fatalf("open section missing %s", need)
		}
	}
	if strings.Contains(open, "window.confirm") || strings.Contains(open, "fetch(") {
		t.Fatal("open section uses confirm or fetch")
	}
}

func TestInstanceDocumentIncludesLexiconOnlyWhenOpen(t *testing.T) {
	var reads int
	templates.SetCensorLexiconLoader(func(context.Context) (runtimecfg.Snapshot, error) {
		reads++
		values := runtimecfg.Defaults()
		values["censor.extra"] = "yeet"
		return values, nil
	})
	t.Cleanup(func() { templates.SetCensorLexiconLoader(nil) })

	var html bytes.Buffer
	if err := templates.AdminSettings("henry", true, nil, "", "", templates.ClipartAccountView{}).Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	if reads != 0 || strings.Contains(html.String(), "yeet") || strings.Contains(html.String(), ">shit<") {
		t.Fatalf("default instance page queried or listed words, reads=%d", reads)
	}
	if !strings.Contains(html.String(), `instance-tab-lexicon`) || !strings.Contains(html.String(), "Curse words") {
		t.Fatal("instance tabs missing the lexicon section")
	}

	html.Reset()
	ctx := context.WithValue(context.Background(), ctxkeys.UISection, "lexicon")
	if err := templates.AdminSettings("henry", true, nil, "", "", templates.ClipartAccountView{}).Render(ctx, &html); err != nil {
		t.Fatal(err)
	}
	if reads != 1 || !strings.Contains(html.String(), "yeet") || !strings.Contains(html.String(), `id="censor-word-list"`) {
		t.Fatalf("open instance document missing the list, reads=%d", reads)
	}
}

type fakeLexicon struct {
	values       runtimecfg.Snapshot
	inspects     int
	action, word string
	updateErr    error
	adminErr     bool
}

func (f *fakeLexicon) Inspect(context.Context, pgtype.UUID) (runtimecfg.Snapshot, error) {
	f.inspects++
	if f.adminErr {
		return nil, fmt.Errorf("administrator access required")
	}
	return f.values, nil
}

func (f *fakeLexicon) Update(_ context.Context, _ pgtype.UUID, action, word string) (runtimecfg.Snapshot, string, error) {
	f.action, f.word = action, word
	if f.adminErr {
		return nil, "", fmt.Errorf("administrator access required")
	}
	if f.updateErr != nil {
		return f.values, "", f.updateErr
	}
	patch, message, err := changeCensorLexicon(f.values, action, word)
	if err != nil {
		return f.values, "", err
	}
	f.values["censor.extra"] = patch["censor.extra"]
	f.values["censor.allow"] = patch["censor.allow"]
	return f.values, message, nil
}

func TestCensorLexiconRoutesMorphTheList(t *testing.T) {
	e := echo.New()
	sm := auth.NewSessionManager("lexicon-test")
	RegisterCensorLexicon(e.Group("/admin"), sm, nil)
	t.Cleanup(func() { templates.SetCensorLexiconLoader(nil) })
	var paths []string
	for _, route := range e.Routes() {
		if strings.Contains(route.Path, "lexicon") {
			paths = append(paths, route.Method+" "+route.Path)
		}
	}
	joined := strings.Join(paths, "\n")
	if !strings.Contains(joined, "GET /admin/settings/lexicon") || !strings.Contains(joined, "POST /admin/settings/lexicon") {
		t.Fatalf("routes %s", joined)
	}

	store := &fakeLexicon{values: runtimecfg.Defaults()}
	store.values["censor.extra"] = "yeet"
	rec, err := callLexicon(sm, handleCensorLexicon(sm, store, false), http.MethodGet, "/admin/settings/lexicon", "", true)
	if err != nil {
		t.Fatal(err)
	}
	body := rec.Body.String()
	if rec.Code != http.StatusOK || store.inspects != 1 {
		t.Fatalf("get status=%d inspects=%d body=%s", rec.Code, store.inspects, body)
	}
	for _, need := range []string{"selector #censor-word-list", `id="censor-word-list"`, "yeet </li>", "filterSignals:{include:/^$/}"} {
		if !strings.Contains(body, need) {
			t.Fatalf("get morph missing %s\n%s", need, body)
		}
	}
	if strings.Contains(body, "window.confirm") || strings.Contains(body, "fetch(") {
		t.Fatal("morph uses confirm or fetch")
	}

	rec, err = callLexicon(sm, handleCensorLexicon(sm, store, true), http.MethodPost, "/admin/settings/lexicon", "action=remove&word=yeet", true)
	if err != nil {
		t.Fatal(err)
	}
	body = rec.Body.String()
	if store.action != "remove" || store.word != "yeet" || !strings.Contains(body, "Removed yeet") || strings.Contains(body, "yeet </li>") {
		t.Fatalf("post action=%s word=%s body=%s", store.action, store.word, body)
	}

	store.updateErr = fmt.Errorf("word is too short")
	rec, err = callLexicon(sm, handleCensorLexicon(sm, store, true), http.MethodPost, "/admin/settings/lexicon", "action=add&word=a", true)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "word is too short") || !strings.Contains(rec.Body.String(), "selector #censor-word-list") {
		t.Fatalf("validation morph status=%d body=%s", rec.Code, rec.Body.String())
	}

	store.adminErr = true
	rec, err = callLexicon(sm, handleCensorLexicon(sm, store, false), http.MethodGet, "/admin/settings/lexicon", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("admin status=%d", rec.Code)
	}

	rec, err = callLexicon(sm, handleCensorLexicon(sm, store, false), http.MethodGet, "/admin/settings/lexicon", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon status=%d", rec.Code)
	}
}

func renderLexicon(t *testing.T, section string) string {
	t.Helper()
	var html bytes.Buffer
	if err := templates.AdminLexiconSection(section).Render(context.Background(), &html); err != nil {
		t.Fatal(err)
	}
	return html.String()
}

func callLexicon(sm *auth.SessionManager, h echo.HandlerFunc, method, target, body string, session bool) (*httptest.ResponseRecorder, error) {
	e := echo.New()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	}
	if session {
		save := httptest.NewRecorder()
		if err := sm.SaveSession(save, req, "44444444-4444-4444-4444-444444444444", "henry", auth.AccessAdmin); err != nil {
			return nil, err
		}
		for _, cookie := range save.Result().Cookies() {
			req.AddCookie(cookie)
		}
		save.Result().Body.Close()
	}
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	err := h(c)
	if err != nil {
		e.HTTPErrorHandler(err, c)
	}
	return rec, nil
}
