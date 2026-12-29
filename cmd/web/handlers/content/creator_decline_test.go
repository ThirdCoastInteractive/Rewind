package content

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/internal/db"
)

func TestDeclineViewLatestMonthAndPeak(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	rows := []*db.ListAnalyzerRollupsRow{
		{UploadsByMonth: []byte(`{
			"2025-09": {"video": 1, "long_views": 400, "long_seconds": 100, "long_dur_n": 1},
			"2026-08": {"video": 4, "long_views": 200},
			"2026-09": {"video": 2, "long_views": 100, "long_seconds": 600, "long_dur_n": 2},
			"2026-10": {"video": 1, "long_views": 10}
		}`), RefreshedAt: pgtype.Timestamptz{Time: now, Valid: true}},
		{UploadsByMonth: []byte(`{"2024-01": 3, "2024-03": {"video": 9}}`), RefreshedAt: pgtype.Timestamptz{Time: now, Valid: true}},
	}
	view := declineView(rows, now)
	if !view.Ready {
		t.Fatal("ready")
	}
	if view.Note != "Lifetime views on videos uploaded that month." {
		t.Fatal(view.Note)
	}
	if view.ChartLabel != "Lifetime views on uploads" {
		t.Fatal(view.ChartLabel)
	}
	if len(view.Cards) != 5 {
		t.Fatalf("%#v", view.Cards)
	}
	if view.Cards[0].Label != "Peak" || view.Cards[0].Value != "400" || view.Cards[0].Detail != "Sep 2025" {
		t.Fatalf("peak %#v", view.Cards[0])
	}
	if view.Cards[1].Label != "Sep 2026" || view.Cards[1].Value != "100" {
		t.Fatalf("latest %#v", view.Cards[1])
	}
	if view.Cards[1].Detail != "down 50% vs Aug 2026 · down 75% vs Sep 2025" {
		t.Fatalf("detail %q", view.Cards[1].Detail)
	}
	if view.Cards[2].Value != "2" || view.Cards[3].Value != "50" || view.Cards[4].Value != "5:00" {
		t.Fatalf("month cards %#v", view.Cards[2:])
	}
	if len(view.Chart) != 14 || view.Chart[0].Month != "2025-09" || view.Chart[0].Count != 400 || view.Chart[0].Height != 100 {
		t.Fatalf("chart start %#v len %d", view.Chart[0], len(view.Chart))
	}
	last := view.Chart[len(view.Chart)-1]
	if last.Month != "2026-10" || last.Count != 10 || last.Height != 4 || last.Text != "10" {
		t.Fatalf("chart end %#v", last)
	}
	jan := view.Chart[4]
	if jan.Month != "2026-01" || jan.Label != "Jan 26" {
		t.Fatalf("january %#v", jan)
	}

	var payload declinePayload
	if err := json.Unmarshal([]byte(view.JSON), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Cards["long"]["12"][0].Value != "200" || payload.Cards["long"]["12"][0].Detail != "Aug 2026" {
		t.Fatalf("12 month peak %#v", payload.Cards["long"]["12"][0])
	}
	if payload.Cards["long"]["all"][0].Value != "400" {
		t.Fatalf("all time peak %#v", payload.Cards["long"]["all"][0])
	}

	empty := declineView([]*db.ListAnalyzerRollupsRow{{
		UploadsByMonth: []byte(`{"2024-01":{"video":2},"2024-02":4}`),
		RefreshedAt:    pgtype.Timestamptz{Time: now, Valid: true},
	}}, now)
	if empty.Ready || empty.Note != declineEmptyNote {
		t.Fatalf("old rollup %#v", empty)
	}
}

func TestComparePhraseNoUploads(t *testing.T) {
	months := []time.Time{
		time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
	}
	views := []int64{0, 100}
	uploads := []int64{0, 2}
	if got := comparePhrase(views, uploads, months, 1, months[0]); got != "no uploads vs Sep 2025" {
		t.Fatal(got)
	}
	uploads[0] = 1
	if got := comparePhrase(views, uploads, months, 1, months[0]); got != "no baseline vs Sep 2025" {
		t.Fatal(got)
	}
	if got := pctPhrase(10, 10); got != "flat" {
		t.Fatal(got)
	}
}

func TestDeclineBothAddsShorts(t *testing.T) {
	now := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	view := declineView([]*db.ListAnalyzerRollupsRow{
		{UploadsByMonth: []byte(`{"2026-09":{"video":1,"long_views":100,"long_seconds":600,"long_dur_n":1,"long_likes":5}}`), RefreshedAt: pgtype.Timestamptz{Time: now, Valid: true}},
		{UploadsByMonth: []byte(`{"2026-09":{"short":1,"short_views":50,"short_seconds":20,"short_dur_n":1,"short_likes":3}}`), RefreshedAt: pgtype.Timestamptz{Time: now, Valid: true}},
	}, now)
	var payload declinePayload
	if err := json.Unmarshal([]byte(view.JSON), &payload); err != nil {
		t.Fatal(err)
	}
	idx := -1
	for i, month := range payload.Months {
		if month == "2026-09" {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatal("missing september")
	}
	if payload.Long.Views[idx] != 100 || payload.Short.Views[idx] != 50 || payload.Both.Views[idx] != 150 {
		t.Fatalf("views long %d short %d both %d", payload.Long.Views[idx], payload.Short.Views[idx], payload.Both.Views[idx])
	}
	if payload.Both.Uploads[idx] != 2 || payload.Both.Avg[idx] != 75 || payload.Both.Length[idx] != 310 || payload.Both.LengthText[idx] != "5:10" {
		t.Fatalf("both avg uploads %d avg %d length %d %s", payload.Both.Uploads[idx], payload.Both.Avg[idx], payload.Both.Length[idx], payload.Both.LengthText[idx])
	}
	if payload.Both.Likes[idx] != 8 {
		t.Fatal(payload.Both.Likes[idx])
	}
	if payload.Cards["short"]["24"][1].Value != "50" || payload.Cards["both"]["24"][3].Value != "75" {
		t.Fatalf("cards short %#v both %#v", payload.Cards["short"]["24"], payload.Cards["both"]["24"])
	}
}

func TestDeclineTabStays(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/creators/x?tab=decline", nil)
	form := readDeskForm(e.NewContext(req, httptest.NewRecorder()), nil)
	if form.Tab != "decline" {
		t.Fatal(form.Tab)
	}
}

func TestSafeCreatorNext(t *testing.T) {
	id := "e4c5c5a0-0326-4957-89ae-5222b667d04b"
	if !safeCreatorNext("/creators/"+id+"?tab=decline", id) {
		t.Fatal("decline return")
	}
	if !safeCreatorNext("/creators/"+id, id) {
		t.Fatal("creator home")
	}
	for _, bad := range []string{
		"https://evil.example/creators/" + id,
		"//evil.example/creators/" + id,
		"/creators/other?tab=decline",
		"/creators/" + id + "/extra",
		"/login",
	} {
		if safeCreatorNext(bad, id) {
			t.Fatal(bad)
		}
	}
}
