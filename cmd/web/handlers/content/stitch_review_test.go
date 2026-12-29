package content

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestReviewChapterClock(t *testing.T) {
	cases := []struct {
		seconds float64
		want    string
	}{
		{0, "0:00"},
		{75, "1:15"},
		{3661, "1:01:01"},
		{-1, "0:00"},
	}
	for _, tc := range cases {
		if got := reviewChapterClock(tc.seconds); got != tc.want {
			t.Fatalf("%v clock %s want %s", tc.seconds, got, tc.want)
		}
	}
}

func TestClampReviewIndex(t *testing.T) {
	if clampReviewIndex(4, 3) != 2 || clampReviewIndex(-1, 3) != 0 || clampReviewIndex(1, 3) != 1 || clampReviewIndex(0, 0) != 0 {
		t.Fatal("index clamp")
	}
}

func TestReviewActionReplacesBoard(t *testing.T) {
	e := echo.New()
	replaced := map[string]bool{}
	record := func(path string) echo.HandlerFunc {
		return func(c echo.Context) error {
			replaced[path] = reviewActionReplacesBoard(c)
			return c.NoContent(http.StatusNoContent)
		}
	}
	e.POST("/api/stitch/projects/:id/ready-for-upload", record("approve"))
	e.POST("/api/stitch/projects/:id/review-note", record("note"))
	e.POST("/api/stitch/projects/:id/review-return", record("return"))
	e.POST("/api/stitch/projects/:id/review-drop", record("drop"))
	e.POST("/api/stitch/projects/:id/review-marks", record("marks"))
	for _, path := range []string{
		"/api/stitch/projects/11111111-1111-1111-1111-111111111111/ready-for-upload",
		"/api/stitch/projects/11111111-1111-1111-1111-111111111111/review-note",
		"/api/stitch/projects/11111111-1111-1111-1111-111111111111/review-return",
		"/api/stitch/projects/11111111-1111-1111-1111-111111111111/review-drop",
		"/api/stitch/projects/11111111-1111-1111-1111-111111111111/review-marks",
	} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		e.ServeHTTP(httptest.NewRecorder(), req)
	}
	if !replaced["approve"] || !replaced["note"] || !replaced["return"] || !replaced["drop"] || replaced["marks"] {
		t.Fatalf("replace board: %+v", replaced)
	}
}

func TestPatchStitchReviewUsesReplaceMode(t *testing.T) {
	body := patchReviewSSE(t, "/api/stitch/projects/:id/ready-for-upload")
	if !strings.Contains(body, "mode replace") || !strings.Contains(body, "selector #stitch-review-board") {
		t.Fatalf("approve patch: %s", body)
	}
	marks := patchReviewSSE(t, "/api/stitch/projects/:id/review-marks")
	if strings.Contains(marks, "mode replace") {
		t.Fatalf("marks should keep the player: %s", marks)
	}
}

func TestRejectedReviewNotePreservesFeedbackForm(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/11111111-1111-1111-1111-111111111111/review-note", nil)
	req.Header.Set("Datastar-Request", "true")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPath("/api/stitch/projects/:id/review-note")
	if err := finishStitchReview(c, nil, 0, stitch.ErrReviewNote); err != nil {
		t.Fatal(err)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "id=\"stitch-review-note-status\"") ||
		!strings.Contains(body, stitch.ReviewUserMessage(stitch.ErrReviewNote)) ||
		strings.Contains(body, "stitch-review-board") {
		t.Fatalf("rejected note should update only its inline status: %s", body)
	}
}

func patchReviewSSE(t *testing.T, path string) string {
	t.Helper()
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/11111111-1111-1111-1111-111111111111/ready-for-upload", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPath(path)
	if err := patchStitchReview(c, templates.StitchReviewView{}, "Ready for upload."); err != nil {
		t.Fatal(err)
	}
	return rec.Body.String()
}

func TestReviewQueueLocation(t *testing.T) {
	if reviewQueueLocation(templates.StitchReviewView{}) != "/review/queue" {
		t.Fatal("empty queue location")
	}
	item := templates.StitchReviewItem{Index: 2}
	if reviewQueueLocation(templates.StitchReviewView{Item: &item}) != "/review/queue?n=2" {
		t.Fatal("later queue location")
	}
	item.Index = 0
	if reviewQueueLocation(templates.StitchReviewView{Item: &item}) != "/review/queue" {
		t.Fatal("first item location")
	}
	if reviewQueueLocation(templates.StitchReviewView{Item: &item, Show: "Kino"}) != "/review/queue?show=Kino" {
		t.Fatal("show on the first item")
	}
	if reviewQueueLocation(templates.StitchReviewView{Show: "Kino Casino"}) != "/review/queue?show=Kino+Casino" {
		t.Fatal("show with no open item")
	}
	item.Index = 2
	if reviewQueueLocation(templates.StitchReviewView{Item: &item, Show: "A&B"}) != "/review/queue?n=2&show=A%26B" {
		t.Fatal("show on a later item")
	}
}

func TestReviewQueueShowPrefersForm(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/review/queue?show=query&n=1", strings.NewReader("show=form&n=4"))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	c := e.NewContext(req, httptest.NewRecorder())
	if reviewQueueShow(c) != "form" || reviewQueueIndex(c) != 4 {
		t.Fatalf("form show %q index %d", reviewQueueShow(c), reviewQueueIndex(c))
	}
	req = httptest.NewRequest(http.MethodGet, "/review/queue?show=Kino+Casino&n=2", nil)
	c = e.NewContext(req, httptest.NewRecorder())
	if reviewQueueShow(c) != "Kino Casino" || reviewQueueIndex(c) != 2 {
		t.Fatalf("query show %q index %d", reviewQueueShow(c), reviewQueueIndex(c))
	}
}

func TestReviewShowFilter(t *testing.T) {
	rows := []*db.ListStitchReviewWaitingRow{
		{Title: "late", ShowName: " zeta ", Portrait: true},
		{Title: "first", ShowName: "Alpha"},
		{Title: "again", ShowName: "alpha"},
		{Title: "blank", ShowName: "  "},
		{Title: "empty", ShowName: ""},
	}
	if got := strings.Join(reviewShowNames(rows), "|"); got != "Alpha|No show|zeta" {
		t.Fatalf("shows: %s", got)
	}
	filtered := filterReviewByShow(rows, "ALPHA")
	if len(filtered) != 2 || filtered[0].Title != "first" || filtered[1].Title != "again" {
		t.Fatalf("alpha filter: %+v", filtered)
	}
	if got := filterReviewByShow(rows, "missing"); len(got) != 0 {
		t.Fatalf("unknown filter: %d", len(got))
	}
	if got := filterReviewByShow(rows, "no show"); len(got) != 2 || got[0].Title != "blank" {
		t.Fatalf("no show: %+v", got)
	}
	jumps := reviewQueueJumps(filtered, "ALPHA")
	if len(jumps) != 2 || jumps[0].Href != "/review/queue?n=0&show=ALPHA" || jumps[0].Show != "Alpha" || jumps[0].Portrait {
		t.Fatalf("first jump: %+v", jumps)
	}
	if jumps[1].Index != 1 || jumps[1].Title != "again" || jumps[1].Href != "/review/queue?n=1&show=ALPHA" {
		t.Fatalf("second jump: %+v", jumps[1])
	}
	plain := reviewQueueJumps(rows[:1], "")
	if len(plain) != 1 || plain[0].Href != "/review/queue?n=0" || plain[0].Show != "zeta" || !plain[0].Portrait {
		t.Fatalf("unfiltered jump: %+v", plain)
	}
}

func TestReviewQueueProjectID(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/review/queue?id=aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", nil)
	c := e.NewContext(req, httptest.NewRecorder())
	if reviewQueueProjectID(c) != "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" {
		t.Fatalf("id %q", reviewQueueProjectID(c))
	}
	req = httptest.NewRequest(http.MethodPost, "/review/queue?id=aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", strings.NewReader("id=bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	c = e.NewContext(req, httptest.NewRecorder())
	if reviewQueueProjectID(c) != "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb" {
		t.Fatalf("form id %q", reviewQueueProjectID(c))
	}
	req = httptest.NewRequest(http.MethodGet, "/review/queue?id=not-a-uuid", nil)
	c = e.NewContext(req, httptest.NewRecorder())
	if reviewQueueProjectID(c) != "" {
		t.Fatalf("junk id %q", reviewQueueProjectID(c))
	}
	id := pgtype.UUID{}
	if err := id.Scan("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	rows := []*db.ListStitchReviewWaitingRow{{ID: id, Title: "first"}, {Title: "second"}}
	if reviewIndexForID(rows, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa") != 0 || reviewIndexForID(rows, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb") != -1 || reviewIndexForID(rows, "") != -1 {
		t.Fatal("queue index for id")
	}
}

func TestLegacyReviewRedirects(t *testing.T) {
	e := echo.New()
	check := func(path, want string, handler echo.HandlerFunc) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		if err := handler(e.NewContext(req, rec)); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != want {
			t.Fatalf("%s -> %d %s, want %s", path, rec.Code, rec.Header().Get("Location"), want)
		}
	}
	check("/stitch/review", "/review", HandleStitchReviewLegacy)
	check("/stitch/review?n=2&show=Kino+Casino", "/review/queue?n=2&show=Kino+Casino", HandleStitchReviewLegacy)
	check("/stitch/review?show=Kino", "/review/queue?show=Kino", HandleStitchReviewLegacy)
	check("/stitch/review/approved?format=shorts", "/review/approved?format=shorts", HandleStitchReviewApprovedLegacy)
}

func TestStitchReviewIssues(t *testing.T) {
	got := stitchReviewIssues()
	want := stitch.ReviewIssueCatalog()
	if len(got) != len(want) {
		t.Fatalf("issues %d want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Key != want[i].Key || got[i].Label != want[i].Label || got[i].Note != want[i].Note {
			t.Fatalf("issue %d: %+v", i, got[i])
		}
	}
}
