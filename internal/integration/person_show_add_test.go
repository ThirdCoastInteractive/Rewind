//go:build integration

package integration

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/internal/people"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestPersonShowAddRealPostReusesTitlesAndPreservesAssociations(t *testing.T) {
	ctx := context.Background()
	dbc, actor, _ := stitchRenderDedupeDB(t, ctx)
	previous := plugin.Current()
	plugin.Reset()
	t.Cleanup(func() { plugin.Reset(); plugin.Use(previous) })
	store := people.NewStore(dbc)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	ben, second, home, theShow, kino := voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID()
	exec(`INSERT INTO creators(id,name) VALUES($1,'Ben Avery'),($2,'The Show'),($3,'Kino')`, home, theShow, kino)
	exec(`INSERT INTO people(id,name,creator_id) VALUES($1,'Ben Avery',$2),($3,'Other Person',NULL)`, ben, home, second)
	exec(`INSERT INTO person_shows(person_id,show_creator_id,role) VALUES($1,$2,'guest')`, ben, kino)
	sm := auth.NewSessionManager("person-show-add-real-post-fixture")
	cookies := httptest.NewRecorder()
	login := httptest.NewRequest(http.MethodGet, "http://localhost:9115/people", nil)
	if err := sm.SaveSession(cookies, login, actor.String(), "fixture", auth.AccessAdmin); err != nil {
		t.Fatal(err)
	}
	post := func(values url.Values) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "http://localhost:9115/people/"+ben.String()+"/shows", strings.NewReader(values.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", "http://localhost:9115")
		for _, cookie := range cookies.Result().Cookies() {
			request.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		c := echo.New().NewContext(request, response)
		c.SetParamNames("id")
		c.SetParamValues(ben.String())
		if err := content.HandlePersonShowAdd(sm, dbc)(c); err != nil {
			t.Fatal(err)
		}
		if response.Code != http.StatusSeeOther {
			t.Fatalf("POST status=%d", response.Code)
		}
		return response
	}
	for _, values := range []url.Values{{"new_show_name": {"  the   SHOW  "}, "role": {"host"}}, {"new_show_name": {" Lemon Party "}, "role": {"co-host"}}, {"new_show_name": {"Lemon Party"}, "role": {"co-host"}}, {"show_id": {theShow.String()}, "role": {"host"}}} {
		response := post(values)
		if !strings.HasSuffix(response.Header().Get("Location"), "?show_linked=1") {
			t.Fatalf("POST did not link: %s", response.Header().Get("Location"))
		}
	}
	var links, names, jobs, scopes int
	var actualHome pgtype.UUID
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM person_shows WHERE person_id=$1`, ben).Scan(&links); err != nil || links != 3 {
		t.Fatalf("additive links=%d %v", links, err)
	}
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM creators WHERE lower(btrim(regexp_replace(name,'\s+',' ','g'))) IN ('the show','lemon party')`).Scan(&names); err != nil || names != 2 {
		t.Fatalf("duplicate title created: %d %v", names, err)
	}
	if err := dbc.QueryRow(ctx, `SELECT creator_id FROM people WHERE id=$1`, ben).Scan(&actualHome); err != nil || actualHome != home {
		t.Fatalf("home creator changed: %v %v", actualHome, err)
	}
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM ml_jobs`).Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("metadata action queued inference: %d %v", jobs, err)
	}
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM voice_campaigns`).Scan(&scopes); err != nil || scopes != 0 {
		t.Fatalf("metadata action started scope: %d %v", scopes, err)
	}
	// Concurrent named creation serializes only that exact title and links both people.
	var wg sync.WaitGroup
	results := make(chan people.ShowLink, 2)
	failures := make(chan error, 2)
	for _, person := range []pgtype.UUID{ben, second} {
		wg.Add(1)
		go func(person pgtype.UUID) {
			defer wg.Done()
			link, err := store.AddShow(ctx, person.String(), "", "Shared New Show", "guest", false)
			results <- link
			failures <- err
		}(person)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	same := ""
	for link := range results {
		if same != "" && same != link.ShowCreatorID {
			t.Fatal("concurrent creation duplicated show")
		}
		same = link.ShowCreatorID
	}
	// Unknown/hidden people cannot leave a newly created orphan behind.
	exec(`UPDATE people SET hidden=true WHERE id=$1`, second)
	if _, err := store.AddShow(ctx, second.String(), "", "Orphan denied", "guest", false); !errors.Is(err, people.ErrUnknownPerson) {
		t.Fatalf("hidden person accepted: %v", err)
	}
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM creators WHERE name='Orphan denied'`).Scan(&names); err != nil || names != 0 {
		t.Fatalf("orphan created: %d %v", names, err)
	}
	if _, err := store.AddShow(ctx, ben.String(), home.String(), "", "host", false); !errors.Is(err, people.ErrShowLinkInvalid) {
		t.Fatalf("personal creator used as show: %v", err)
	}
	duplicateA, duplicateB := voiceMatchUUID(), voiceMatchUUID()
	exec(`INSERT INTO creators(id,name) VALUES($1,'Duplicate Show'),($2,' duplicate   show ')`, duplicateA, duplicateB)
	if _, err := store.AddShow(ctx, ben.String(), "", "Duplicate Show", "guest", false); !errors.Is(err, people.ErrShowNameAmbiguous) {
		t.Fatalf("ambiguous exact title guessed: %v", err)
	}
	// The real person page exposes newly linked shows to Find appearances immediately.
	request := httptest.NewRequest(http.MethodGet, "http://localhost:9115/people/"+ben.String(), nil)
	for _, cookie := range cookies.Result().Cookies() {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	c := echo.New().NewContext(request, response)
	c.SetParamNames("id")
	c.SetParamValues(ben.String())
	if err := content.HandlePersonPage(sm, dbc)(c); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"The Show", "Lemon Party", `action="/people/` + ben.String() + `/shows"`} {
		if !strings.Contains(response.Body.String(), want) {
			t.Fatalf("real person page missing %s", want)
		}
	}
}
