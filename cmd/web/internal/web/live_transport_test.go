package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
)

func TestLiveStreamTransportSupportsMoreThanTwelveStreamsAndCancels(t *testing.T) {
	const count = 13
	e := echo.New()
	e.Use(liveStreamTransport, gzipMiddleware())
	var started atomic.Int32
	var canceled atomic.Int32
	e.GET("/api/jobs/stream", func(c echo.Context) error {
		started.Add(1)
		c.Response().Header().Set(echo.HeaderContentType, "text/event-stream")
		if _, err := c.Response().Write([]byte("data: connected\n\n")); err != nil {
			return err
		}
		c.Response().Flush()
		<-c.Request().Context().Done()
		canceled.Add(1)
		return nil
	})
	e.GET("/normal", func(c echo.Context) error { return c.String(http.StatusOK, "normal") })
	server := httptest.NewServer(e)
	defer server.Close()

	type stream struct {
		conn *websocket.Conn
		data chan liveStreamFrame
	}
	streams := make([]stream, count)
	for i := range streams {
		conn, _, err := dialLiveStream(t, server.URL, "/api/jobs/stream", nil)
		if err != nil {
			t.Fatalf("dial stream %d: %v", i, err)
		}
		streams[i] = stream{conn: conn, data: make(chan liveStreamFrame, 3)}
		go func(s stream) {
			defer close(s.data)
			for {
				var frame liveStreamFrame
				if err := s.conn.ReadJSON(&frame); err != nil {
					return
				}
				s.data <- frame
				if frame.Type == "data" || frame.Type == "headers" {
					continue
				}
			}
		}(streams[i])
		if err := conn.WriteJSON(liveStreamRequest{Type: "request"}); err != nil {
			t.Fatalf("send request %d: %v", i, err)
		}
	}
	waitFor(t, func() bool { return started.Load() == count })
	for i, s := range streams {
		want := []string{"headers", "data"}
		for _, typ := range want {
			select {
			case frame := <-s.data:
				if frame.Type != typ {
					t.Fatalf("stream %d frame type = %q, want %q", i, frame.Type, typ)
				}
				if typ == "headers" && (frame.Status != http.StatusOK || frame.Headers[echo.HeaderContentType] != "text/event-stream") {
					t.Fatalf("stream %d headers = %#v", i, frame)
				}
				if typ == "data" && frame.Data != "data: connected\n\n" {
					t.Fatalf("stream %d data = %q", i, frame.Data)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("stream %d did not receive %s frame", i, typ)
			}
		}
	}

	resp, err := http.Get(server.URL + "/normal")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("normal GET status = %d", resp.StatusCode)
	}

	for _, s := range streams {
		_ = s.conn.Close()
	}
	waitFor(t, func() bool { return canceled.Load() == count })
}

func TestLiveStreamTransportForwardsOnlyAllowedHeadersAndCookies(t *testing.T) {
	e := echo.New()
	e.Use(liveStreamTransport, gzipMiddleware())
	e.GET("/api/settings/live", func(c echo.Context) error {
		if got := c.Request().Header.Get(echo.HeaderAccept); got != "text/event-stream" {
			t.Errorf("Accept = %q", got)
		}
		if got := c.Request().Header.Get(echo.HeaderAcceptEncoding); got != "" {
			t.Errorf("Accept-Encoding = %q, want removed", got)
		}
		if got := c.Request().Header.Get("Datastar-Request"); got != "true" {
			t.Errorf("Datastar-Request = %q", got)
		}
		if got := c.Request().Header.Get("Authorization"); got != "Bearer should-not-forward" {
			t.Errorf("Authorization = %q, want preserved", got)
		}
		cookie, err := c.Cookie("session")
		if err != nil || cookie.Value != "valid" {
			t.Errorf("session cookie = %#v, err=%v", cookie, err)
		}
		c.Response().Header().Set(echo.HeaderContentType, "text/event-stream")
		_, _ = c.Response().Write([]byte("data: ok\n\n"))
		c.Response().Flush()
		return nil
	})
	server := httptest.NewServer(e)
	defer server.Close()
	conn, _, err := dialLiveStream(t, server.URL, "/api/settings/live", func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer should-not-forward")
		req.AddCookie(&http.Cookie{Name: "session", Value: "valid"})
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.WriteJSON(liveStreamRequest{Type: "request", Headers: map[string]string{"Datastar-Request": "true", "Accept": "application/json", "last-event-id": "event-7"}}); err != nil {
		t.Fatal(err)
	}
	readFrame(t, conn, "headers")
	readFrame(t, conn, "data")
}

func TestLiveStreamTransportReturnsHandlerAuthError(t *testing.T) {
	e := echo.New()
	e.Use(liveStreamTransport, gzipMiddleware())
	e.GET("/api/jobs/stream", func(echo.Context) error { return echo.NewHTTPError(http.StatusUnauthorized, "login required") })
	server := httptest.NewServer(e)
	defer server.Close()
	conn, _, err := dialLiveStream(t, server.URL, "/api/jobs/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.WriteJSON(liveStreamRequest{Type: "request"}); err != nil {
		t.Fatal(err)
	}
	frame := readFrame(t, conn, "headers")
	if frame.Status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", frame.Status)
	}
	readFrame(t, conn, "data")
	readFrame(t, conn, "end")
}

func TestLiveStreamTransportDoesNotEndCommittedFailedStream(t *testing.T) {
	e := echo.New()
	e.Use(liveStreamTransport)
	e.GET("/api/jobs/stream", func(c echo.Context) error {
		c.Response().Header().Set(echo.HeaderContentType, "text/event-stream")
		_, _ = c.Response().Write([]byte("data: partial\n\n"))
		c.Response().Flush()
		return errors.New("stream failed")
	})
	server := httptest.NewServer(e)
	defer server.Close()
	conn, _, err := dialLiveStream(t, server.URL, "/api/jobs/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.WriteJSON(liveStreamRequest{Type: "request"}); err != nil {
		t.Fatal(err)
	}
	readFrame(t, conn, "headers")
	readFrame(t, conn, "data")
	_, _, err = conn.ReadMessage()
	if !websocket.IsCloseError(err, websocket.CloseInternalServerErr) {
		t.Fatalf("close error = %v, want internal server error after partial stream", err)
	}
}

func TestLiveStreamTransportRecognizesDatastarWriterCommit(t *testing.T) {
	e := echo.New()
	e.Use(liveStreamTransport)
	e.GET("/api/jobs/index", func(c echo.Context) error {
		if err := datastar.NewSSE(c.Response().Writer, c.Request()).PatchSignals([]byte(`{"jobs":1}`)); err != nil {
			return err
		}
		return errors.New("stream failed after datastar patch")
	})
	server := httptest.NewServer(e)
	defer server.Close()
	conn, _, err := dialLiveStream(t, server.URL, "/api/jobs/index", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.WriteJSON(liveStreamRequest{Type: "request"}); err != nil {
		t.Fatal(err)
	}
	readFrame(t, conn, "headers")
	readFrame(t, conn, "data")
	_, _, err = conn.ReadMessage()
	if !websocket.IsCloseError(err, websocket.CloseInternalServerErr) {
		t.Fatalf("close error = %v, want internal server error after datastar patch", err)
	}
}

func TestLiveStreamTransportRejectsOriginAndDisallowedUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name       string
		path       string
		origin     string
		wantStatus int
	}{
		{name: "missing origin", path: "/api/jobs/stream", wantStatus: http.StatusForbidden},
		{name: "cross origin", path: "/api/jobs/stream", origin: "http://evil.example", wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := echo.New()
			e.Use(liveStreamTransport, gzipMiddleware())
			e.GET("/api/jobs/stream", func(c echo.Context) error { return c.NoContent(http.StatusNoContent) })
			server := httptest.NewServer(e)
			defer server.Close()
			req, _ := http.NewRequest(http.MethodGet, server.URL+tc.path, nil)
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "websocket")
			req.Header.Set("Sec-WebSocket-Version", "13")
			req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			req.Header.Set("Sec-WebSocket-Protocol", liveStreamSubprotocol)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}
		})
	}

	e := echo.New()
	e.Use(liveStreamTransport, gzipMiddleware())
	var called atomic.Bool
	e.GET("/api/videos/:id/stream", func(c echo.Context) error {
		called.Store(true)
		return c.NoContent(http.StatusNoContent)
	})
	server := httptest.NewServer(e)
	defer server.Close()
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/videos/abc/stream", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	req.Header.Set("Sec-WebSocket-Protocol", liveStreamSubprotocol)
	req.Header.Set("Origin", server.URL)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || !called.Load() {
		t.Fatalf("media route was intercepted: status=%d called=%v", resp.StatusCode, called.Load())
	}
}

func TestLiveStreamTransportRejectsUnapprovedRequestHeader(t *testing.T) {
	e := echo.New()
	e.Use(liveStreamTransport, gzipMiddleware())
	e.GET("/api/jobs/stream", func(echo.Context) error { t.Fatal("handler should not run"); return nil })
	server := httptest.NewServer(e)
	defer server.Close()
	conn, _, err := dialLiveStream(t, server.URL, "/api/jobs/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.WriteJSON(liveStreamRequest{Type: "request", Headers: map[string]string{"Authorization": "bad"}}); err != nil {
		t.Fatal(err)
	}
	_, _, err = conn.ReadMessage()
	if err == nil {
		t.Fatal("expected websocket policy close")
	}
	if !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
		t.Fatalf("close error = %v, want policy violation", err)
	}
}

func dialLiveStream(t *testing.T, baseURL, path string, customize func(*http.Request)) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	requestHeader := http.Header{}
	requestHeader.Set("Origin", baseURL)
	dialer := websocket.Dialer{Subprotocols: []string{liveStreamSubprotocol}}
	if customize != nil {
		req, _ := http.NewRequest(http.MethodGet, baseURL+path, nil)
		req.Header = requestHeader
		customize(req)
		requestHeader = req.Header
	}
	return dialer.Dial("ws"+strings.TrimPrefix(baseURL, "http")+path, requestHeader)
}

func readFrame(t *testing.T, conn *websocket.Conn, want string) liveStreamFrame {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var frame liveStreamFrame
	if err := conn.ReadJSON(&frame); err != nil {
		t.Fatalf("read %s frame: %v", want, err)
	}
	if frame.Type != want {
		t.Fatalf("frame type = %q, want %q", frame.Type, want)
	}
	return frame
}

func waitFor(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ready() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for stream state")
}
