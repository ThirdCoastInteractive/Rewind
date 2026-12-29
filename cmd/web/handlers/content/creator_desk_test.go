package content

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/internal/db"
)

func TestSearchFormatsAllOrNone(t *testing.T) {
	if deskFormatFilter(nil) != nil {
		t.Fatal("none")
	}
	if deskFormatFilter([]string{"video", "livestream", "short"}) != nil {
		t.Fatal("all three")
	}
	got := deskFormatFilter([]string{"livestream"})
	if len(got) != 1 || got[0] != "livestream" {
		t.Fatalf("%v", got)
	}
}

func TestDeskChipNarrowsThenClears(t *testing.T) {
	channels := []*db.Channel{
		{ID: testDeskID(t, "00000000-0000-0000-0000-000000000001"), Uploader: "TheQuartering"},
		{ID: testDeskID(t, "00000000-0000-0000-0000-000000000002"), Uploader: "QuarteringVlogs"},
	}
	form := deskForm{All: true, Scope: "spoken", Tab: "search"}
	chips := deskChips("creator", channels, form)
	if len(chips) != 2 || !chips[0].On || !chips[1].On {
		t.Fatalf("%#v", chips)
	}
	if chips[0].Href != "/creators/creator?ch=00000000-0000-0000-0000-000000000002&tab=search" {
		t.Fatalf("narrow %s", chips[0].Href)
	}
	narrowed := deskForm{All: false, Chosen: []string{channels[1].ID.String()}, Scope: "spoken", Tab: "search"}
	back := deskChips("creator", channels, narrowed)
	if back[0].On || !back[1].On {
		t.Fatalf("pressed %#v %#v", back[0], back[1])
	}
	if back[0].Href != "/creators/creator?tab=search" {
		t.Fatalf("widen %s", back[0].Href)
	}
}

func TestIdleDeskOpensDecline(t *testing.T) {
	e := echo.New()
	idle := readDeskForm(e.NewContext(httptest.NewRequest(http.MethodGet, "/creators/x", nil), httptest.NewRecorder()), nil)
	if idle.Tab != "decline" {
		t.Fatalf("idle %s", idle.Tab)
	}
	explicit := readDeskForm(e.NewContext(httptest.NewRequest(http.MethodGet, "/creators/x?tab=search", nil), httptest.NewRecorder()), nil)
	if explicit.Tab != "search" {
		t.Fatalf("explicit %s", explicit.Tab)
	}
	queried := readDeskForm(e.NewContext(httptest.NewRequest(http.MethodGet, "/creators/x?lq=camera&ls=spoken&lg=0&lx=0", nil), httptest.NewRecorder()), nil)
	if queried.Tab != "search" {
		t.Fatalf("query %s", queried.Tab)
	}
	asked := readDeskForm(e.NewContext(httptest.NewRequest(http.MethodGet, "/creators/x?ask=camera", nil), httptest.NewRecorder()), nil)
	if asked.Tab != "ask" {
		t.Fatalf("ask %s", asked.Tab)
	}
	home := creatorPath("creator", deskValues(deskForm{}, nil, "decline"))
	if home != "/creators/creator?tab=decline" {
		t.Fatalf("decline link %s", home)
	}
	search := creatorPath("creator", deskValues(deskForm{}, nil, "search"))
	if search != "/creators/creator?tab=search" {
		t.Fatalf("search link %s", search)
	}
}

func TestReadDeskForm(t *testing.T) {
	channels := []*db.Channel{{ID: testDeskID(t, "00000000-0000-0000-0000-00000000000a"), Uploader: "One"}}
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/creators/x?q=red&scope=nope&also=&format=video&format=short&format=livestream&ch=00000000-0000-0000-0000-00000000000a", nil)
	c := e.NewContext(req, httptest.NewRecorder())
	form := readDeskForm(c, channels)
	if form.Tab != "search" || form.Query != "red" || form.Scope != "spoken" || !form.ShowAlso || !form.All {
		t.Fatalf("%#v", form)
	}
	if deskFormatFilter(form.Formats) != nil {
		t.Fatalf("formats %#v", form.Formats)
	}
}

func TestAddMonthJSONAndBars(t *testing.T) {
	counts := map[string]int64{}
	addMonthJSON(counts, []byte(`{"2024-01":{"video":2,"livestream":1,"short":0},"2024-03":4}`))
	addMonthJSON(counts, []byte(`[{"month":"2024-03","count":1}]`))
	if counts["2024-01"] != 3 || counts["2024-03"] != 5 {
		t.Fatalf("%v", counts)
	}
	bars := monthBars(counts, 24)
	if len(bars) != 3 || bars[2].Count != 5 || bars[2].Height != 100 {
		t.Fatalf("%#v", bars)
	}
	if bars[0].Label != "Jan 24" {
		t.Fatalf("label %q", bars[0].Label)
	}
	if bars[0].Month != "2024-01" || bars[2].Month != "2024-03" {
		t.Fatalf("months %#v", bars)
	}
}

func TestMarkSnippetUnderlinesTheWord(t *testing.T) {
	parts := markSnippet("crazy people, showed up", []string{"people"})
	got := ""
	marked := ""
	for _, part := range parts {
		got += part.Text
		if part.On {
			marked += part.Text
		}
	}
	if got != "crazy people, showed up" || marked != "people" {
		t.Fatalf("text %q marked %q parts %#v", got, marked, parts)
	}
}

func TestReadLayersAndSearch(t *testing.T) {
	e := echo.New()
	raw := "/creators/x?lq=red&ls=title&lg=0&lx=0&lq=night&ls=spoken&lg=0&lx=1&lq=truck&ls=chat&lg=1&lx=0" +
		"&avail=public&avail=unlisted&avail=members_only&avail=private&avail=deleted"
	req := httptest.NewRequest(http.MethodGet, raw, nil)
	form := readDeskForm(e.NewContext(req, httptest.NewRecorder()), nil)
	if deskAvailFilter(form.Avails) != nil {
		t.Fatalf("all five avail %#v", form.Avails)
	}
	layers := searchLayers(form)
	if len(layers) != 3 {
		t.Fatalf("%#v", layers)
	}
	if layers[0].Query != "red" || layers[0].Scope != "title" || layers[0].Group != 0 || layers[0].Exclude {
		t.Fatalf("include %#v", layers[0])
	}
	if layers[1].Query != "night" || layers[1].Scope != "spoken" || !layers[1].Exclude {
		t.Fatalf("exclude %#v", layers[1])
	}
	if layers[2].Query != "truck" || layers[2].Scope != "chat" || layers[2].Group != 1 || layers[2].Exclude {
		t.Fatalf("or %#v", layers[2])
	}
	one := httptest.NewRequest(http.MethodGet, "/creators/x?avail=public", nil)
	got := deskAvailFilter(readDeskForm(e.NewContext(one, httptest.NewRecorder()), nil).Avails)
	if len(got) != 1 || got[0] != "public" {
		t.Fatalf("%v", got)
	}
	groups := deskGroups(nil)
	if len(groups) != 1 || len(groups[0].Layers) != 1 || groups[0].Layers[0].Scope != "spoken" {
		t.Fatalf("%#v", groups)
	}
	capped := httptest.NewRequest(http.MethodGet, "/creators/x?lq=1&lq=2&lq=3&lq=4&lq=5&lq=6&lq=7&lg=99&lx=1", nil)
	gotLayers := readDeskForm(e.NewContext(capped, httptest.NewRecorder()), nil).Layers
	if len(gotLayers) != deskLayerCap || gotLayers[0].Group != deskGroupMax || !gotLayers[0].Exclude {
		t.Fatalf("%#v", gotLayers)
	}
}

func TestLegacyQueryBecomesLayers(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/creators/x?q=red&also=blue&orq=green&scope=title", nil)
	form := readDeskForm(e.NewContext(req, httptest.NewRecorder()), nil)
	if len(form.Layers) != 3 {
		t.Fatalf("%#v", form.Layers)
	}
	if form.Layers[0].Query != "red" || form.Layers[0].Scope != "title" || form.Layers[0].Group != 0 {
		t.Fatalf("q %#v", form.Layers[0])
	}
	if form.Layers[1].Query != "blue" || form.Layers[1].Group != 0 {
		t.Fatalf("also %#v", form.Layers[1])
	}
	if form.Layers[2].Query != "green" || form.Layers[2].Group != 1 || form.Layers[2].Scope != "title" {
		t.Fatalf("or %#v", form.Layers[2])
	}
	href := creatorPath("creator", deskValues(form, nil, "search"))
	if strings.Contains(href, "?q=") || strings.Contains(href, "&q=") || strings.Contains(href, "orq=") || strings.Contains(href, "also=") {
		t.Fatalf("legacy keys %s", href)
	}
	if !strings.Contains(href, "lq=red") || !strings.Contains(href, "lq=green") || !strings.Contains(href, "lx=0") {
		t.Fatalf("layers %s", href)
	}
	ask := askLayers(deskForm{Ask: "what about the camera", Layers: form.Layers})
	if len(ask) != 3 || ask[0].Query != "red" {
		t.Fatalf("ask corpus %#v", ask)
	}
	plain := askLayers(deskForm{Ask: "camera"})
	if len(plain) != 1 || plain[0].Query != "camera" || plain[0].Scope != "spoken" {
		t.Fatalf("plain %#v", plain)
	}
}

func TestMonthBarLinksKeepLayers(t *testing.T) {
	bars := monthBars(map[string]int64{"2024-03": 2}, 24)
	linked := withMonthLinks(bars, "creator", deskForm{
		Layers: []deskLayer{{Query: "red", Scope: "spoken"}},
	})
	if len(linked) != 1 {
		t.Fatalf("%#v", linked)
	}
	href := linked[0].Href
	if !strings.Contains(href, "from=2024-03-01") || !strings.Contains(href, "to=2024-03-31") || !strings.Contains(href, "lq=red") {
		t.Fatalf("%s", href)
	}
	if bars[0].Href != "" {
		t.Fatal("idle bars stay unlinked")
	}
}

func testDeskID(t *testing.T, raw string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(raw); err != nil {
		t.Fatal(err)
	}
	return id
}
