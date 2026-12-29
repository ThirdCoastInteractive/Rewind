package video_api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/db"
)

func TestRegisterVideoSuggestions(t *testing.T) {
	e := echo.New()
	RegisterVideoSuggestions(e.Group("/api"), nil, nil)
	found := map[string]bool{}
	for _, route := range e.Routes() {
		found[route.Method+" "+route.Path] = true
	}
	for _, want := range []string{
		"POST /api/videos/:id/source-layout/detect",
		"POST /api/videos/:id/show-segments/suggest",
	} {
		if !found[want] {
			t.Errorf("missing %s in %#v", want, found)
		}
	}
}

func TestDetectAndSuggestRequireASession(t *testing.T) {
	e := echo.New()
	sm := auth.NewSessionManager("test-secret")
	for _, h := range []echo.HandlerFunc{
		HandleDetectSourceLayout(sm, nil),
		HandleSuggestShowSegments(sm, nil),
	} {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"timestamp":1}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		c := e.NewContext(req, httptest.NewRecorder())
		c.SetParamNames("id")
		c.SetParamValues("11111111-1111-1111-1111-111111111111")
		err := h(c)
		httpErr, ok := err.(*echo.HTTPError)
		if !ok || httpErr.Code != http.StatusUnauthorized {
			t.Fatalf("err = %#v, want 401", err)
		}
	}
}

func TestReadLayoutTimestamp(t *testing.T) {
	e := echo.New()
	cases := []struct {
		name, body, ct string
		want           float64
		bad            bool
	}{
		{name: "json", body: `{"timestamp":12.5}`, ct: echo.MIMEApplicationJSON, want: 12.5},
		{name: "missing", body: `{}`, ct: echo.MIMEApplicationJSON, want: 0},
		{name: "negative", body: `{"timestamp":-0.1}`, ct: echo.MIMEApplicationJSON, bad: true},
		{name: "form", body: "timestamp=3.25", ct: echo.MIMEApplicationForm, want: 3.25},
		{name: "form junk", body: "timestamp=nope", ct: echo.MIMEApplicationForm, bad: true},
		{name: "empty", body: "", ct: "", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			if tc.ct != "" {
				req.Header.Set(echo.HeaderContentType, tc.ct)
			}
			got, err := readLayoutTimestamp(e.NewContext(req, httptest.NewRecorder()))
			if tc.bad {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestSourceLayoutPreviewFromTool(t *testing.T) {
	view, err := sourceLayoutPreviewFromTool(`{"confident":false,"layout":{"mode":"two_speakers","crops":[{"name":"screen","x":0,"y":0,"width":1,"height":0.5},{"name":"host","x":0.1,"y":0.5,"width":0.4,"height":0.4}]}}`, 90)
	if err != nil {
		t.Fatal(err)
	}
	if view.Confident || len(view.Crops) != 2 || view.Crops[1].Name != "host" || view.Timestamp != 90 {
		t.Fatalf("%#v", view)
	}
	if _, err = sourceLayoutPreviewFromTool(`{"layout":{"crops":[]}}`, 0); err == nil {
		t.Fatal("empty crops should fail")
	}
}

func TestShowSegmentsFromToolKeepsNamedKinds(t *testing.T) {
	items, coverage, err := showSegmentsFromTool(`{"coverage":"","labels":[
		{"start":0,"end":10,"kind":"ad_read"},
		{"start":10,"end":20,"kind":"music"},
		{"start":20,"end":30,"kind":"lyrics"},
		{"start":30,"end":40,"kind":"talk"},
		{"start":40,"end":50,"kind":"credits"},
		{"start":50,"end":60,"kind":"other"},
		{"start":70,"end":70,"kind":"talk"}
	]}`)
	if err != nil {
		t.Fatal(err)
	}
	if coverage != "" || len(items) != 5 {
		t.Fatalf("items=%d coverage=%q", len(items), coverage)
	}
	if items[0].Kind != "ad_read" || items[3].Kind != "talk" || items[4].Kind != "credits" {
		t.Fatalf("%#v", items)
	}
	_, coverage, err = showSegmentsFromTool(`{"coverage":"no transcript cues for this video","labels":[]}`)
	if err != nil || coverage != "no transcript cues for this video" {
		t.Fatalf("coverage %q err %v", coverage, err)
	}
}

func TestSourceLayoutChangedOnlyAfterAWrite(t *testing.T) {
	when := pgtype.Timestamptz{Time: time.Unix(10, 0).UTC(), Valid: true}
	before := &db.GetStitchSourceLayoutRow{Layout: []byte(`{"mode":"two_speakers"}`), Confident: true, FaceVerified: true, UpdatedAt: when}
	if sourceLayoutChanged(before, true, before, false) {
		t.Fatal("same row should not be restored")
	}
	if sourceLayoutChanged(nil, false, nil, true) {
		t.Fatal("missing row that stayed missing should not be cleared again")
	}
	if !sourceLayoutChanged(nil, false, before, false) {
		t.Fatal("a preview insert must be cleared")
	}
	bumped := *before
	bumped.UpdatedAt.Time = when.Time.Add(time.Second)
	if !sourceLayoutChanged(before, true, &bumped, false) {
		t.Fatal("a confident save changes updated_at and must be restored")
	}
}

func TestSuggestionMessageHidesSQL(t *testing.T) {
	if suggestionMessage(errBadTimestamp) != errBadTimestamp.Error() {
		t.Fatal("tool-facing text should stay")
	}
	if suggestionMessage(echoError("SQLSTATE 42703")) != "Suggestion failed." {
		t.Fatal("sql errors should not be shown")
	}
}

type echoError string

func (e echoError) Error() string { return string(e) }
