//go:build integration

package integration

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestPersonQuickNameConfirmAndSave(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	source, keeper, fresh := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO people(id,name,aliases) VALUES($1,'','{}'),($2,'Kept Person','{}'),($3,'','{}')`, source, keeper, fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO person_aliases(person_id,alias) VALUES($1,'Known Alias')`, keeper); err != nil {
		t.Fatal(err)
	}
	previous := plugin.Current()
	plugin.Reset()
	t.Cleanup(func() { plugin.Reset(); plugin.Use(previous) })
	sm := auth.NewSessionManager("quick-name-test-secret")
	cookies := httptest.NewRecorder()
	if err := sm.SaveSession(cookies, httptest.NewRequest("GET", "http://localhost/people", nil), uuid.NewString(), "fixture", auth.AccessAdmin); err != nil {
		t.Fatal(err)
	}
	submit := func(id, name, target string) string {
		t.Helper()
		form := url.Values{"return": {"inline"}, "name": {name}, "merge_target": {target}}
		req := httptest.NewRequest("POST", "http://localhost/people/"+id+"/rename", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, cookie := range cookies.Result().Cookies() {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.SetParamNames("id")
		c.SetParamValues(id)
		if err := content.HandlePersonRename(sm, dbc)(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK || rec.Header().Get("Location") != "" {
			t.Fatalf("unexpected navigation: %d %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if body := submit(source, " known alias ", ""); !strings.Contains(body, "Merge into Kept Person") {
		t.Fatalf("missing confirmation: %s", body)
	}
	var untouched bool
	if err := dbc.Pool.QueryRow(ctx, `SELECT merged_into IS NULL AND name='' FROM people WHERE id=$1`, source).Scan(&untouched); err != nil || !untouched {
		t.Fatalf("preview wrote data: %v", err)
	}
	if body := submit(source, "Known Alias", fresh); !strings.Contains(body, "matching person changed") {
		t.Fatalf("unmatched target accepted: %s", body)
	}
	if body := submit(source, "Known Alias", keeper); !strings.Contains(body, "Merged") {
		t.Fatalf("merge failed: %s", body)
	}
	var merged string
	if err := dbc.Pool.QueryRow(ctx, `SELECT merged_into::text FROM people WHERE id=$1`, source).Scan(&merged); err != nil || merged != keeper {
		t.Fatalf("wrong keeper: %s %v", merged, err)
	}
	if body := submit(fresh, "New Person", ""); !strings.Contains(body, "Name saved") {
		t.Fatalf("save failed: %s", body)
	}
	var name string
	if err := dbc.Pool.QueryRow(ctx, `SELECT name FROM people WHERE id=$1`, fresh).Scan(&name); err != nil || name != "New Person" {
		t.Fatalf("wrong name: %s %v", name, err)
	}
}
