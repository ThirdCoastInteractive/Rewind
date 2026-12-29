package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

func TestSkipGzipDownloadsAndStreams(t *testing.T) {
	e := echo.New()
	rec := httptest.NewRecorder()
	skip := []string{
		"/api/stitch/abc/download",
		"/api/videos/x/download",
		"/api/videos/x/stream",
		"/api/videos/x/streams/index.m3u8",
		"/api/stitch/abc/stream",
		"/mcp",
		"/api/ml/jobs/clear",
		"/api/ml/jobs/pause",
		"/extension/rewind-chrome.zip",
		"/admin/debug/pprof/",
	}
	for _, path := range skip {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept", "text/event-stream")
		if !skipGzip(e.NewContext(req, rec)) {
			t.Fatalf("%s should skip gzip even when the client accepts an event stream", path)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/exports/stream", nil)
	req.Header.Set("Range", "bytes=0-1")
	if !skipGzip(e.NewContext(req, rec)) {
		t.Fatal("range requests should skip gzip")
	}

	compress := []string{
		"/stitch/abc",
		"/exports/stream",
		"/api/jobs/stream",
		"/api/jobs/abc/logs/stream",
		"/api/clip-exports/abc/stream",
		"/api/show-notes/abc/producer/stream",
		"/api/show-notes/abc/scene/stream",
		"/api/extension/status/stream",
	}
	for _, path := range compress {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept", "text/event-stream")
		if skipGzip(e.NewContext(req, rec)) {
			t.Fatalf("%s should gzip", path)
		}
	}
}

func TestGzipSSEFlushesBeforeHandlerReturns(t *testing.T) {
	const event = "data: hello-before-return\n\n"
	for _, path := range []string{"/exports/stream", "/api/jobs/stream", "/api/jobs/abc/logs/stream"} {
		t.Run(path, func(t *testing.T) {
			e := echo.New()
			e.Use(gzipMiddleware())
			rec := httptest.NewRecorder()
			var flushed []byte
			e.GET(path, func(c echo.Context) error {
				c.Response().Header().Set(echo.HeaderContentType, "text/event-stream")
				if _, err := io.WriteString(c.Response(), event); err != nil {
					return err
				}
				before := append([]byte(nil), rec.Body.Bytes()...)
				if plain, err := gzipPlaintext(before); err == nil && bytes.Contains(plain, []byte("hello-before-return")) {
					t.Fatalf("event was readable before flush: %q (%d bytes)", plain, len(before))
				}
				c.Response().Flush()
				// Captured while this handler is still on the stack, before gzip.Close.
				flushed = append([]byte(nil), rec.Body.Bytes()...)
				if len(flushed) <= len(before) {
					t.Fatalf("flush did not release compressed bytes: before=%d after=%d", len(before), len(flushed))
				}
				plain, err := gzipPlaintext(flushed)
				if err != nil || !bytes.Contains(plain, []byte("hello-before-return")) {
					t.Fatalf("flushed bytes are not the event yet: plain=%q err=%v raw=%x", plain, err, flushed)
				}
				return nil
			})

			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Accept", "text/event-stream")
			req.Header.Set(echo.HeaderAcceptEncoding, "gzip")
			e.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status %d", rec.Code)
			}
			if rec.Header().Get(echo.HeaderContentEncoding) != "gzip" {
				t.Fatalf("content-encoding %q", rec.Header().Get(echo.HeaderContentEncoding))
			}
			if !bytes.HasPrefix(flushed, []byte{0x1f, 0x8b}) {
				t.Fatalf("flush did not emit a gzip header: %x", flushed)
			}
			plain, err := gzipPlaintext(rec.Body.Bytes())
			if err != nil {
				t.Fatalf("final gzip body: %v", err)
			}
			if string(plain) != event {
				t.Fatalf("final body %q", plain)
			}
		})
	}
}

func TestGzipMiddlewareSkipsMediaMCPAndRange(t *testing.T) {
	cases := []struct {
		path        string
		rangeHeader string
	}{
		{path: "/api/videos/x/stream"},
		{path: "/api/videos/x/streams/index.m3u8"},
		{path: "/api/stitch/abc/stream"},
		{path: "/api/stitch/abc/download"},
		{path: "/mcp"},
		{path: "/extension/rewind-chrome.zip"},
		{path: "/admin/debug/pprof/"},
		{path: "/api/ml/jobs/clear"},
		{path: "/api/ml/jobs/pause"},
		{path: "/exports/stream", rangeHeader: "bytes=0-1"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			e := echo.New()
			e.Use(gzipMiddleware())
			const body = "data: not-compressed\n\n"
			e.GET(tc.path, func(c echo.Context) error {
				c.Response().Header().Set(echo.HeaderContentType, "text/event-stream")
				_, err := io.WriteString(c.Response(), body)
				c.Response().Flush()
				return err
			})
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Accept", "text/event-stream")
			req.Header.Set(echo.HeaderAcceptEncoding, "gzip")
			if tc.rangeHeader != "" {
				req.Header.Set("Range", tc.rangeHeader)
			}
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			if rec.Header().Get(echo.HeaderContentEncoding) != "" {
				t.Fatalf("content-encoding %q", rec.Header().Get(echo.HeaderContentEncoding))
			}
			if !strings.Contains(rec.Body.String(), "not-compressed") {
				t.Fatalf("body %q", rec.Body.String())
			}
		})
	}
}

// gzipPlaintext reads a gzip member. A flushed-but-not-closed stream has no
// trailer yet; the event bytes are still available to the client.
func gzipPlaintext(b []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	out, err := io.ReadAll(r)
	if len(out) > 0 && err == io.ErrUnexpectedEOF {
		return out, nil
	}
	return out, err
}
