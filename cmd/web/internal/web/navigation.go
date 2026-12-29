package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
)

type pageResponse struct {
	bytes.Buffer
	header http.Header
	status int
}

func (r *pageResponse) Header() http.Header    { return r.header }
func (r *pageResponse) WriteHeader(status int) { r.status = status }
func (r *pageResponse) Flush()                 {} // Templ may flush fragments into this buffer.

// pageNavigation uses the existing authenticated MPA handlers to render SSE pages.
// GET page requests, and form posts that ask for navigation, become SSE patches.
// API, media, and session requests retain their original HTTP semantics.
func pageNavigation(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		r := c.Request()
		r = r.WithContext(context.WithValue(r.Context(), ctxkeys.CurrentPath, r.URL.Path))
		r = r.WithContext(context.WithValue(r.Context(), ctxkeys.UISection, c.QueryParam("section")))
		c.SetRequest(r)
		if r.Method == http.MethodGet && navigationPath(r.URL.Path) {
			c.Response().Header().Add("Vary", "X-Rewind-Navigation")
		}
		if !wantsPageNavigation(r) {
			return next(c)
		}
		original := c.Response()
		defer c.SetResponse(original)
		capture := &pageResponse{header: make(http.Header), status: http.StatusOK}
		c.SetResponse(echo.NewResponse(capture, c.Echo()))
		c.SetRequest(r.WithContext(context.WithValue(r.Context(), ctxkeys.PageNavigation, true)))
		err := next(c)
		c.SetResponse(original)
		for key, values := range capture.header {
			if key == "Content-Type" || key == "Content-Length" || key == "Location" {
				continue
			}
			for _, value := range values {
				original.Header().Add(key, value)
			}
		}
		sse := datastar.NewSSE(original, r)
		if location := capture.header.Get("Location"); location != "" {
			encoded, _ := json.Marshal(location)
			return sse.ExecuteScript("window.RewindNavigation.redirect(" + string(encoded) + ")")
		}
		if err != nil || (capture.status >= 400 && !bytes.Contains(capture.Bytes(), []byte(`id="page-content"`))) {
			return sse.ExecuteScript("window.RewindNavigation.fail('Unable to load this page. Your current page is still open.')")
		}
		if !bytes.Contains(capture.Bytes(), []byte(`id="page-content"`)) {
			if r.Method != http.MethodGet {
				return sse.ExecuteScript("window.location.reload()")
			}
			return sse.ExecuteScript("window.RewindNavigation.hardLoad()")
		}
		if err := sse.ExecuteScript("window.RewindNavigation.beforeSwap()"); err != nil {
			return err
		}
		if err := sse.PatchElements(capture.String(), datastar.WithSelectorID("page-content"), datastar.WithModeReplace()); err != nil {
			return err
		}
		return sse.ExecuteScript("window.RewindNavigation.afterSwap()")
	}
}

// wantsPageNavigation turns a shell request into an SSE patch.
// GET is limited to real pages. POST follows the same path when a form asks
// for it, so a redirect can swap the page instead of reloading the document.
func wantsPageNavigation(r *http.Request) bool {
	if r.Header.Get("X-Rewind-Navigation") != "true" {
		return false
	}
	switch r.Method {
	case http.MethodGet:
		return navigationPath(r.URL.Path)
	case http.MethodPost, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

func navigationPath(path string) bool {
	if path == "/" {
		return true
	}
	if path == "/exports/stream" || path == "/exports/list" || strings.HasPrefix(path, "/exports/job/") || path == "/agents/events" || path == "/agents/stream" {
		return false
	}
	for _, prefix := range []string{"/videos", "/channels", "/creators", "/follows", "/visual", "/people", "/network", "/investigate", "/wiki", "/timeline", "/clips", "/clipping", "/models", "/exports", "/stitch", "/review", "/calendar", "/show-notes", "/jobs", "/agents", "/upload", "/settings", "/admin", "/producer"} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}
