//go:build integration

package content

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type episodeSourceAuth struct {
	plugin.Authn
	actor *plugin.Actor
}

func (a episodeSourceAuth) Current(*http.Request) (*plugin.Actor, error) { return a.actor, nil }

type episodeSourceAccess map[string]bool

func (a episodeSourceAccess) Allow(_ context.Context, _ *plugin.Actor, action, resource string) bool {
	return action != plugin.ActionVideoWrite || a[resource]
}

func TestCreatorEpisodeSourceFromSharedUploader(t *testing.T) {
	dbc := batchMergeHandlerDB(t)
	ctx := context.Background()
	tenant, foreign, owner := uuid.New(), uuid.New(), uuid.New()
	show, uploader := uuid.New(), uuid.New()
	mixed, private, otherWorkspace := uuid.New(), uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{show, uploader} {
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,$2)`, id, id.String()); err != nil {
			t.Fatal(err)
		}
	}
	for id, name := range map[uuid.UUID]string{mixed: "Mixed uploader", private: "Private archive", otherWorkspace: "Foreign archive"} {
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,uploader,creator_id) VALUES($1,'integration',$2,$3,$4)`, id, id.String(), name, uploader); err != nil {
			t.Fatal(err)
		}
	}
	permissions := episodeSourceAccess{}
	add := func(channel, workspace uuid.UUID, title string, allowed bool) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := dbc.Pool.Exec(ctx, `INSERT INTO videos(id,src,title,archived_by,channel_row_id,tenant_id) VALUES($1,$2,$3,$4,$5,$6)`, id, id.String(), title, owner, channel, workspace); err != nil {
			t.Fatal(err)
		}
		permissions[id.String()] = allowed
		return id
	}
	episode := add(mixed, tenant, "Program #12", true)
	add(mixed, tenant, "Other program", true)
	add(mixed, tenant, "Program #13 denied", false)
	add(mixed, foreign, "Program #14 foreign", true)
	add(private, tenant, "Program #15 private", false)
	add(otherWorkspace, foreign, "Program #16 foreign", true)
	actor := &plugin.Actor{UserID: owner.String(), Name: "curator", TenantID: tenant.String(), Roles: []string{"user"}}
	plugin.Use(plugin.Set{Authn: episodeSourceAuth{actor: actor}, Authz: permissions})
	t.Cleanup(plugin.Reset)
	sm := auth.NewSessionManager("title-link-test")
	first := httptest.NewRecorder()
	c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/creators/"+show.String(), nil), first)
	c.SetParamNames("id")
	c.SetParamValues(show.String())
	if err := HandleCreatorViewPage(sm, dbc)(c); err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(first.Body.String(), `id="creator-episodes"`)
	section, _, _ = strings.Cut(section, "</section>")
	if !found || !strings.Contains(section, "Mixed uploader") || strings.Contains(section, "Private archive") || strings.Contains(section, "Foreign archive") {
		t.Fatalf("incorrect source options on channel-less show page: %s", section)
	}
	submit := func(channel uuid.UUID, preview bool) string {
		t.Helper()
		signals, _ := json.Marshal(episodeLinkSignals{ChannelID: channel.String(), TitleRegex: `^Program #(\d+)`, Page: 1})
		request := httptest.NewRequest(http.MethodPost, "/creators/"+show.String()+"/episodes/link", strings.NewReader(string(signals)))
		request.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(request, rec)
		c.SetParamNames("id")
		c.SetParamValues(show.String())
		if err := handleCreatorEpisodeLink(sm, dbc, preview)(c); err != nil {
			t.Fatal(err)
		}
		return rec.Body.String()
	}
	page := submit(mixed, true)
	for _, expected := range []string{"Mixed uploader", "Program #12", "New link", "Link new matches"} {
		if !strings.Contains(page, expected) {
			t.Fatalf("preview missing %q: %s", expected, page)
		}
	}
	for _, hidden := range []string{"Private archive", "Foreign archive", "Program #13", "Program #14"} {
		if strings.Contains(page, hidden) {
			t.Fatalf("preview leaked %q", hidden)
		}
	}
	for _, invalid := range []uuid.UUID{private, otherWorkspace} {
		if page := submit(invalid, false); !strings.Contains(page, "Choose a channel.") {
			t.Fatalf("unexpected unauthorized apply: %s", page)
		}
	}
	if page := submit(mixed, false); !strings.Contains(page, "Linked 1 videos.") {
		t.Fatalf("unexpected apply: %s", page)
	}
	var count int
	var onlySelected bool
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*),bool_and(video_id=$2 AND episode_number=12) FROM video_shows WHERE show_creator_id=$1`, show, episode).Scan(&count, &onlySelected); err != nil || count != 1 || !onlySelected {
		t.Fatalf("unexpected linked videos: count=%d selected=%v err=%v", count, onlySelected, err)
	}
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM channels WHERE creator_id=$1`, show).Scan(&count); err != nil || count != 0 {
		t.Fatalf("show acquired channels: %d, %v", count, err)
	}
}
