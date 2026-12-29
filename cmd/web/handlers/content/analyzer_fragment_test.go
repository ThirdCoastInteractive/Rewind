package content

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/templates"
)

func TestAnalyzerFragmentQueryErrorKeepsPreviousResults(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/channels/analyze?name=Ada&q=budget", nil)
	req.Header.Set("X-Rewind-Fragment", "analyzer-search")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	if err := analyzerFragmentQueryError(c, "analyzer-search", "Search failed."); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.Header().Get(echo.HeaderContentType), "text/event-stream") {
		t.Fatalf("content-type %q", rec.Header().Get(echo.HeaderContentType))
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"applied(", "analyzer-search-content", `id="page-content"`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("fragment error included %q:\n%s", forbidden, body)
		}
	}
	if !strings.Contains(body, "Search failed.") || !strings.Contains(body, `data-fragment-status="analyzer-search"`) {
		t.Fatalf("fragment error missing status update:\n%s", body)
	}
	if analyzerFragmentStatusKind("analyzer-restore") != "analyzer-search" {
		t.Fatal("restore failures must use the search status")
	}
}

func TestAnalyzerIndexShowsLoadingInsteadOfEmptyBeforeFragment(t *testing.T) {
	var b strings.Builder
	if err := templates.AnalyzerIndex("tester", "", nil, "Loading channels…").Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	if !strings.Contains(html, "Loading channels…") || strings.Contains(html, "No channels match.") {
		t.Fatalf("index shell should communicate pending results, not an empty result: %s", html)
	}
}
