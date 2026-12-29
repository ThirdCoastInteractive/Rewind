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

func TestStitchLibraryArchiveQuery(t *testing.T) {
	e := echo.New()
	hidden := e.NewContext(httptest.NewRequest(http.MethodGet, "/stitch?results=1&q=cut&user=me", nil), httptest.NewRecorder())
	if stitchLibraryIncludeArchived(hidden) {
		t.Fatal("default list includes archived projects")
	}
	if strings.Contains(stitchLibraryPageQuery(hidden, false), "archived") {
		t.Fatal("default page links keep an archived filter")
	}

	shown := e.NewContext(httptest.NewRequest(http.MethodGet, "/stitch?results=1&archived=1&q=cut&user=me", nil), httptest.NewRecorder())
	if !stitchLibraryIncludeArchived(shown) {
		t.Fatal("archived=1 was ignored")
	}
	if got := stitchLibraryPageQuery(shown, true); got != "archived=1&q=cut&user=me" {
		t.Fatalf("page query = %s", got)
	}

	view := templates.StitchLibraryView{FolderMode: "folder", IncludeArchived: true, Query: "cut"}
	args := stitchLibraryListParams(&view, 2)
	if !args.IncludeArchived || args.FolderMode != "all" || args.Query == nil || *args.Query != "cut" || args.PageOffset != stitchLibraryPageSize {
		t.Fatal("list filter did not include archived projects")
	}
	view.IncludeArchived = false
	view.Query = ""
	args = stitchLibraryListParams(&view, 1)
	if args.IncludeArchived {
		t.Fatal("default list filter includes archived projects")
	}
}

func TestStitchLibraryArchiveReturnURL(t *testing.T) {
	e := echo.New()
	okReq := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/x/archive", strings.NewReader("next="+url.QueryEscape("/stitch?archived=1&q=cut")))
	okReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if got := stitchLibraryReturnURL(e.NewContext(okReq, httptest.NewRecorder())); got != "/stitch?archived=1&q=cut" {
		t.Fatalf("return = %s", got)
	}
	badReq := httptest.NewRequest(http.MethodPost, "/api/stitch/projects/x/archive", strings.NewReader("next="+url.QueryEscape("https://evil.example/stitch")))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if got := stitchLibraryReturnURL(e.NewContext(badReq, httptest.NewRecorder())); got != "/stitch" {
		t.Fatalf("return = %s", got)
	}
}
