package vision_api

import (
	"github.com/labstack/echo/v4"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestVisualVideoLabelsUseHumanNames(t *testing.T) {
	if got := visualVideoLabel("", ""); got != "Untitled video" {
		t.Fatal(got)
	}
	if got := visualVideoLabel(" Example ", " Creator "); got != "Example · Creator" {
		t.Fatal(got)
	}
}
func TestIndexErrorsReturnToIndexingPanel(t *testing.T) {
	e := echo.New()
	response := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/visual-index", strings.NewReader("video_id=fixture"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c := e.NewContext(req, response)
	if err := visualIndexError(c, echo.NewHTTPError(400, "invalid start")); err != nil {
		t.Fatal(err)
	}
	location, err := url.Parse(response.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if location.Query().Get("section") != "indexing" || location.Query().Get("video_id") != "fixture" || location.Query().Get("err") != "invalid start" {
		t.Fatal(location.String())
	}
}
func TestIndexJSONErrorsPreserveAPIError(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest("POST", "/api/visual-index", nil)
	req.Header.Set("Content-Type", "application/json")
	c := e.NewContext(req, httptest.NewRecorder())
	want := echo.NewHTTPError(400, "invalid range")
	if got := visualIndexError(c, want); got != want {
		t.Fatal("API error changed")
	}
}
