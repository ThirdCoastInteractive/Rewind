package content

import (
	"context"
	"github.com/labstack/echo/v4"
	"net/http/httptest"
	"strings"
	"testing"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type analyzerLiveGuard struct{}

func (analyzerLiveGuard) Allow(context.Context, *plugin.Actor, string, string) bool { return true }

func TestAnalyzerNewSearchTasksFailClosedUnderLiveGuards(t *testing.T) {
	plugin.Reset()
	t.Cleanup(plugin.Reset)
	plugin.Use(plugin.Set{Authz: analyzerLiveGuard{}})
	c := echo.New().NewContext(httptest.NewRequest("GET", "/channels/analyze?name=test&scope=title&q=match&ask=match&widen=1", nil), httptest.NewRecorder())
	search := templates.AnalyzerSearchView{}
	// Nil DB makes any accidental unscoped query fail; the Live gate must run first.
	runAnalyzerSearch(c, nil, nil, &search)
	if !strings.Contains(search.Err, "workspace-scoped") || len(search.Hits) != 0 || search.Matched != 0 {
		t.Fatalf("Live search did not fail closed: %+v", search)
	}
	page := templates.AnalyzerPageData{Ask: templates.AnalyzerAskView{Question: "match"}}
	fillAnalyzerTasks(c, nil, nil, &page)
	if !strings.Contains(page.Ask.Err, "workspace-scoped") || page.Ask.Answer != "" || len(page.Ask.Citations) != 0 || len(page.Subject.Links) != 0 || page.Subject.Note == "" {
		t.Fatalf("Live answer/scope did not fail closed: %+v", page)
	}
}
