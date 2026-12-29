//go:build integration

package integration

import (
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/content"
	"thirdcoast.systems/rewind/internal/frames"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestVideoPeopleNameAndAutocomplete(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	video, path := faceTestVideo(t, dbc)
	asset, err := frames.Resolve(video.String(), path, 10)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := frames.MediaFingerprint(asset)
	_, err = dbc.Pool.Exec(ctx, `INSERT INTO embedding_models(id,name,revision,recipe,dimensions,license) VALUES('video-people-test','antelopev2','r','r',512,'test')`)
	if err != nil {
		t.Fatal(err)
	}
	var set pgtype.UUID
	err = dbc.Pool.QueryRow(ctx, `INSERT INTO face_index_sets(video_id,model_id,asset_fingerprint,interval_seconds,start_ts,end_ts,status,active) VALUES($1,'video-people-test',$2,5,0,10,'succeeded',true) RETURNING id`, video, fingerprint).Scan(&set)
	if err != nil {
		t.Fatal(err)
	}
	var faces []pgtype.UUID
	for i := 0; i < 3; i++ {
		var id pgtype.UUID
		err = dbc.Pool.QueryRow(ctx, `INSERT INTO face_observations(set_id,sample_index,face_index,sample_ts,frame_ref,width,height,box,score,eligible,embedding) VALUES($1,$2,0,$2::integer,'fixture',100,100,'{"x1":0,"y1":0,"x2":40,"y2":40}',.9,true,$3::vector) RETURNING id`, set, i, "[1"+strings.Repeat(",0", 511)+"]").Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		faces = append(faces, id)
	}
	previous := plugin.Current()
	plugin.Reset()
	t.Cleanup(func() { plugin.Reset(); plugin.Use(previous) })
	sm := auth.NewSessionManager("video-people-test-secret")
	cookie := httptest.NewRecorder()
	if err = sm.SaveSession(cookie, httptest.NewRequest("GET", "http://localhost/", nil), uuid.NewString(), "fixture", auth.AccessAdmin); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, id string, form url.Values, handler echo.HandlerFunc) string {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range cookie.Result().Cookies() {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.SetParamNames("id")
		c.SetParamValues(id)
		if err := handler(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 200 {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	submit := func(face pgtype.UUID, name, target string) string {
		return call("POST", "/faces/"+face.String()+"/name", face.String(), url.Values{"name": {name}, "person_id": {target}}, content.HandleVideoFaceName(sm, dbc))
	}
	if body := submit(faces[0], "Playback Person", ""); !strings.Contains(body, "Assigned to") {
		t.Fatal(body)
	}
	var person pgtype.UUID
	if err = dbc.Pool.QueryRow(ctx, `SELECT person_id FROM face_observations WHERE id=$1 AND assignment='manual'`, faces[0]).Scan(&person); err != nil || !person.Valid {
		t.Fatalf("assignment: %v", err)
	}
	if body := submit(faces[1], "Playback Person", ""); !strings.Contains(body, "Confirm the assignment") {
		t.Fatal(body)
	}
	var unassigned bool
	if err = dbc.Pool.QueryRow(ctx, `SELECT person_id IS NULL FROM face_observations WHERE id=$1`, faces[1]).Scan(&unassigned); err != nil || !unassigned {
		t.Fatalf("confirmation mutated: %v", err)
	}
	if body := submit(faces[1], "Playback Person", person.String()); !strings.Contains(body, "Assigned to") {
		t.Fatal(body)
	}
	var corrections int
	if err = dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM face_corrections WHERE video_id=$1 AND person_id=$2`, video, person).Scan(&corrections); err != nil || corrections != 2 {
		t.Fatalf("corrections %d: %v", corrections, err)
	}
	_, err = dbc.Pool.Exec(ctx, `INSERT INTO person_aliases(person_id,alias,offensive) VALUES($1,'Public Nick',false),($1,'Private Nick',true)`, person)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		found bool
	}{{"Play", true}, {"Public Nick", true}, {"Private Nick", false}} {
		body := call("GET", "/people/name-options?field="+faces[0].String()+"&q="+url.QueryEscape(tc.query), "", nil, content.HandlePersonNameOptions(sm, dbc))
		if strings.Contains(body, `value="Playback Person"`) != tc.found {
			t.Fatalf("autocomplete %s: %s", tc.query, body)
		}
	}
	body := call("GET", "/videos/"+video.String()+"/people", video.String(), nil, content.HandleVideoPeople(sm, dbc))
	if strings.Count(body, `id="person-quick-name-`+person.String()+`"`) != 1 || !strings.Contains(body, "Show in player") {
		t.Fatalf("grouped playback gallery: %s", body)
	}
	_, err = dbc.Pool.Exec(ctx, `UPDATE face_index_sets SET active=false WHERE id=$1`, set)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = vision.NameUnassignedFace(ctx, dbc, faces[2], pgtype.UUID{}, "Stale New Name"); err == nil {
		t.Fatal("stale face accepted")
	}
	var count int
	if err = dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM people WHERE name='Stale New Name'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphan name created %d: %v", count, err)
	}
}
