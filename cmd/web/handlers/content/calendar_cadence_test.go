package content

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/templates"
)

func TestRegisterCadenceRoute(t *testing.T) {
	e := echo.New()
	RegisterCadence(nil, nil, nil)
	RegisterCadence(e.Group(""), nil, nil)
	for _, route := range e.Routes() {
		if route.Method == http.MethodPost && route.Path == "/calendar/cadence" {
			return
		}
	}
	t.Fatalf("missing POST /calendar/cadence")
}

func TestCadenceWorkspaceURL(t *testing.T) {
	if got := templates.CadenceWorkspaceURL("  /calendar/series?channel=abc#old"); got != "/calendar/series?channel=abc#cadence-rules" {
		t.Fatalf("got %s", got)
	}
	if got := templates.CadenceWorkspaceURL(""); got != "/calendar/series#cadence-rules" {
		t.Fatalf("got %s", got)
	}
}

func TestCadencePageURL(t *testing.T) {
	form := url.Values{"channel": {"abc"}, "date": {"2026-11-03"}, "series": {"ser"}}
	got := cadencePageURL(postCadence(t, form), "Cadence saved.")
	want := "/calendar/series?channel=abc&date=2026-11-03&series=ser&notice=Cadence+saved.#cadence-rules"
	if got != want {
		t.Fatalf("got %s", got)
	}
}

func TestReadCadenceDrafts(t *testing.T) {
	form := url.Values{}
	form.Add("rules_present", "1")
	form.Add("op", "save")
	form.Add("rule_kind_0", "short")
	form.Add("rule_day_0", "3")
	form.Add("rule_day_0", "1")
	form.Add("rule_enabled_0", "false")
	form.Add("rule_enabled_0", "true")
	form.Add("rule_start_0", "08:00:00")
	form.Add("rule_end_0", "23:00")
	form.Add("rule_interval_0", "60")
	form.Add("rule_interval_max_0", "90")
	form.Add("rule_fixed_0", "ignored")
	form.Add("rule_kind_1", "long")
	form.Add("rule_day_1", "5")
	form.Add("rule_enabled_1", "false")
	form.Add("rule_fixed_1", "9:00, 12:00, 9:00")
	form.Add("rule_id_1", "not-a-uuid")
	rows, err := readCadenceDrafts(postCadence(t, form))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || !rows[0].Enabled || rows[1].Enabled {
		t.Fatalf("rows %+v", rows)
	}
	if len(rows[0].Days) != 2 || rows[0].Days[0] != 1 || rows[0].Days[1] != 3 {
		t.Fatalf("days %+v", rows[0].Days)
	}
	rules, err := cadenceRulesForSave(rows)
	if err != nil {
		t.Fatal(err)
	}
	short := rules[0]
	if short.Kind != "short" || short.StartTime != "08:00" || short.EndTime != "23:00" || short.IntervalMin != 60 || short.IntervalMaxMin != 90 || len(short.FixedTimes) != 0 {
		t.Fatalf("short %+v", short)
	}
	if short.Enabled == nil || !*short.Enabled {
		t.Fatal("short should be enabled")
	}
	long := rules[1]
	if long.Kind != "long" || long.ID != "" || len(long.FixedTimes) != 2 || long.FixedTimes[0] != "09:00" || long.FixedTimes[1] != "12:00" {
		t.Fatalf("long %+v", long)
	}
	if long.Enabled == nil || *long.Enabled {
		t.Fatal("long should be disabled")
	}
}

func TestCadenceSaveRejects(t *testing.T) {
	if _, err := cadenceRulesForSave([]cadenceDraft{{Kind: "short", Days: []int{1}, Start: "22:00", End: "08:00"}}); err == nil {
		t.Fatal("expected window error")
	}
	if _, err := cadenceRulesForSave([]cadenceDraft{{Kind: "long", Days: []int{1}}}); err == nil {
		t.Fatal("expected clock error")
	}
	if _, err := cadenceRulesForSave([]cadenceDraft{{Kind: "series", Days: []int{1}}}); err == nil {
		t.Fatal("expected kind error")
	}
	if _, err := cadenceRulesForSave([]cadenceDraft{{Kind: "short", Days: []int{1}, Interval: "90", IntervalMax: "30"}}); err == nil || !strings.Contains(err.Error(), "maximum") {
		t.Fatal(err)
	}
	rules, err := cadenceRulesForSave([]cadenceDraft{{Kind: "short", Days: []int{2}}})
	if err != nil {
		t.Fatal(err)
	}
	if rules[0].IntervalMin != 60 || rules[0].IntervalMaxMin != 60 || rules[0].StartTime != "08:00" || rules[0].EndTime != "23:00" {
		t.Fatalf("defaults %+v", rules[0])
	}
}

func TestApplyCadenceOp(t *testing.T) {
	rows := []cadenceDraft{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	out, mode, err := applyCadenceOp("remove:1", rows)
	if err != nil || mode != "edit" || len(out) != 2 || out[0].ID != "a" || out[1].ID != "c" || rows[1].ID != "b" {
		t.Fatalf("remove out=%+v rows=%+v mode=%s err=%v", out, rows, mode, err)
	}
	added, mode, err := applyCadenceOp("add-long", out)
	if err != nil || mode != "edit" || len(added) != 3 || added[2].Kind != "long" || !added[2].Enabled {
		t.Fatalf("add %+v %s %v", added, mode, err)
	}
	if _, mode, err = applyCadenceOp("save", added); err != nil || mode != "save" {
		t.Fatal(mode, err)
	}
	if _, _, err = applyCadenceOp("", added); err == nil {
		t.Fatal("empty op")
	}
	if _, _, err = applyCadenceOp("remove:9", added); err == nil {
		t.Fatal("bad index")
	}
}

func TestNormalizeClock(t *testing.T) {
	if clock, ok := normalizeClock("08:00:00"); !ok || clock != "08:00" {
		t.Fatalf("got %s %v", clock, ok)
	}
	if clock, ok := normalizeClock("8:05"); !ok || clock != "08:05" {
		t.Fatalf("got %s %v", clock, ok)
	}
	if _, ok := normalizeClock("nope"); ok {
		t.Fatal("accepted nope")
	}
}

func postCadence(t *testing.T, form url.Values) echo.Context {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/calendar/cadence", strings.NewReader(form.Encode()))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	return echo.New().NewContext(req, httptest.NewRecorder())
}
