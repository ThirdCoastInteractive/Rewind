package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

const (
	liveStreamSubprotocol  = "rewind.sse.v1"
	liveStreamReadLimit    = 16 << 10
	liveStreamReadTimeout  = 5 * time.Second
	liveStreamWriteTimeout = 10 * time.Second
)

type liveStreamRequest struct {
	Type    string            `json:"type"`
	Headers map[string]string `json:"headers"`
}

type liveStreamFrame struct {
	Type    string            `json:"type"`
	Status  int               `json:"status,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Data    string            `json:"data,omitempty"`
}

// liveStreamTransport bridges allowlisted SSE handlers over same-origin WebSockets.
func liveStreamTransport(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		r := c.Request()
		if !websocket.IsWebSocketUpgrade(r) {
			return next(c)
		}
		if !isLiveStreamPath(r.URL.Path) {
			return next(c)
		}
		if r.Method != http.MethodGet {
			return c.NoContent(http.StatusMethodNotAllowed)
		}
		if !sameOriginRequest(r) {
			return c.NoContent(http.StatusForbidden)
		}
		if !offersSubprotocol(r, liveStreamSubprotocol) {
			return c.NoContent(http.StatusBadRequest)
		}

		upgrader := websocket.Upgrader{
			Subprotocols: []string{liveStreamSubprotocol},
			CheckOrigin:  func(req *http.Request) bool { return sameOriginRequest(req) },
		}
		conn, err := upgrader.Upgrade(c.Response(), r, nil)
		if err != nil {
			return nil // Upgrade writes its own HTTP error response.
		}
		defer conn.Close()
		conn.SetReadLimit(liveStreamReadLimit)
		if err := conn.SetReadDeadline(time.Now().Add(liveStreamReadTimeout)); err != nil {
			closeLiveStream(conn, websocket.ClosePolicyViolation, "request deadline failed")
			return nil
		}
		var request liveStreamRequest
		if err := conn.ReadJSON(&request); err != nil || request.Type != "request" {
			closeLiveStream(conn, websocket.ClosePolicyViolation, "expected request frame")
			return nil
		}
		headers, ok := allowedLiveStreamHeaders(request.Headers)
		if !ok {
			closeLiveStream(conn, websocket.ClosePolicyViolation, "unsupported request headers")
			return nil
		}
		if err := conn.SetReadDeadline(time.Time{}); err != nil {
			closeLiveStream(conn, websocket.CloseInternalServerErr, "read deadline failed")
			return nil
		}

		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		requestWithContext := r.WithContext(ctx)
		requestWithContext.Header = r.Header.Clone()
		requestWithContext.Header.Del(echo.HeaderAcceptEncoding)
		for key, values := range headers {
			if len(values) > 0 {
				requestWithContext.Header.Set(key, values[0])
			}
		}
		requestWithContext.Header.Set(echo.HeaderAccept, "text/event-stream")
		c.SetRequest(requestWithContext)
		defer c.SetRequest(r)

		writer := &liveStreamResponseWriter{conn: conn, header: make(http.Header), cancel: cancel}
		originalResponse := c.Response()
		response := echo.NewResponse(writer, c.Echo())
		response.Status = http.StatusOK
		c.SetResponse(response)
		defer c.SetResponse(originalResponse)

		readerDone := make(chan struct{})
		go func() {
			defer close(readerDone)
			for {
				messageType, _, readErr := conn.ReadMessage()
				if readErr != nil || messageType != websocket.PongMessage {
					cancel()
					return
				}
			}
		}()

		streamFailed := false
		if err := middleware.RecoverWithConfig(middleware.RecoverConfig{DisableErrorHandler: true})(next)(c); err != nil {
			if writer.committed() || c.Response().Committed {
				streamFailed = true
			} else {
				c.Error(err)
			}
		}
		if !streamFailed {
			writer.end()
		}
		closeCode := websocket.CloseNormalClosure
		if streamFailed {
			closeCode = websocket.CloseInternalServerErr
		}
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(closeCode, ""), time.Now().Add(liveStreamWriteTimeout))
		cancel()
		_ = conn.Close()
		<-readerDone
		return nil
	}
}

func isLiveStreamPath(path string) bool {
	p := strings.Split(strings.Trim(path, "/"), "/")
	segment := func(i int) bool { return i < len(p) && p[i] != "" }
	switch {
	case path == "/api/settings/live", path == "/api/jobs/stream", path == "/api/jobs/index", path == "/api/models/operations", path == "/api/extension/status/stream", path == "/exports/stream":
		return true
	case len(p) == 5 && p[0] == "api" && p[1] == "agent" && p[2] == "runs" && segment(3) && p[4] == "events":
		return true
	case len(p) == 5 && p[0] == "api" && p[1] == "stitch" && p[2] == "projects" && segment(3) && p[4] == "events":
		return true
	case len(p) == 4 && p[0] == "api" && p[1] == "videos" && segment(2) && p[3] == "live":
		return true
	case len(p) == 5 && p[0] == "api" && p[1] == "videos" && segment(2) && p[3] == "transcript" && p[4] == "progress":
		return true
	case len(p) == 4 && p[0] == "api" && p[1] == "clip-exports" && segment(2) && p[3] == "stream":
		return true
	case len(p) == 4 && p[0] == "api" && p[1] == "jobs" && segment(2) && p[3] == "status":
		return true
	case len(p) == 5 && p[0] == "api" && p[1] == "jobs" && segment(2) && p[3] == "logs" && p[4] == "stream":
		return true
	case len(p) == 4 && p[0] == "api" && p[1] == "show-notes" && segment(2) && p[3] == "events":
		return true
	case len(p) == 5 && p[0] == "api" && p[1] == "show-notes" && segment(2) && p[3] == "content" && segment(4):
		return true
	case len(p) == 5 && p[0] == "api" && p[1] == "show-notes" && segment(2) && p[3] == "producer" && p[4] == "stream":
		return true
	case len(p) == 5 && p[0] == "api" && p[1] == "show-notes" && segment(2) && p[3] == "scene" && p[4] == "stream":
		return true
	default:
		return false
	}
}

func sameOriginRequest(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if forwarded := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); forwarded != "" {
		scheme = strings.ToLower(forwarded)
	}
	return strings.EqualFold(u.Host, r.Host) && strings.EqualFold(u.Scheme, scheme)
}

func offersSubprotocol(r *http.Request, required string) bool {
	for _, protocol := range websocket.Subprotocols(r) {
		if protocol == required {
			return true
		}
	}
	return false
}

func allowedLiveStreamHeaders(input map[string]string) (http.Header, bool) {
	allowed := map[string]struct{}{
		strings.ToLower(echo.HeaderAccept): {}, "datastar-request": {}, strings.ToLower(echo.HeaderContentType): {}, "last-event-id": {},
	}
	out := make(http.Header, len(input)+1)
	for key, value := range input {
		canonical := http.CanonicalHeaderKey(key)
		if _, ok := allowed[strings.ToLower(canonical)]; !ok {
			return nil, false
		}
		out.Set(canonical, value)
	}
	out.Set(echo.HeaderAccept, "text/event-stream")
	return out, true
}

func closeLiveStream(conn *websocket.Conn, code int, message string) {
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, message), time.Now().Add(liveStreamWriteTimeout))
}

type liveStreamResponseWriter struct {
	conn       *websocket.Conn
	header     http.Header
	status     int
	headerSent bool
	err        error
	cancel     context.CancelFunc
	mu         sync.Mutex
}

func (w *liveStreamResponseWriter) Header() http.Header { return w.header }

func (w *liveStreamResponseWriter) committed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.headerSent
}

func (w *liveStreamResponseWriter) WriteHeader(status int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.headerSent || w.err != nil {
		return
	}
	w.status = status
	if err := w.sendHeadersLocked(); err != nil {
		w.failLocked(err)
	}
}

func (w *liveStreamResponseWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return 0, w.err
	}
	if !w.headerSent {
		if w.status == 0 {
			w.status = http.StatusOK
		}
		if err := w.sendHeadersLocked(); err != nil {
			w.failLocked(err)
			return 0, err
		}
	}
	if len(data) == 0 {
		return 0, nil
	}
	if err := w.writeFrame(liveStreamFrame{Type: "data", Data: string(data)}); err != nil {
		w.failLocked(err)
		return 0, err
	}
	return len(data), nil
}

func (w *liveStreamResponseWriter) Flush() { _ = w.FlushError() }

func (w *liveStreamResponseWriter) FlushError() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return w.err
	}
	if !w.headerSent {
		if w.status == 0 {
			w.status = http.StatusOK
		}
		if err := w.sendHeadersLocked(); err != nil {
			w.failLocked(err)
			return err
		}
	}
	return nil
}

func (w *liveStreamResponseWriter) sendHeadersLocked() error {
	if w.headerSent {
		return nil
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.header.Get(echo.HeaderContentType) == "" && w.status < 400 {
		w.header.Set(echo.HeaderContentType, "text/event-stream")
	}
	if err := w.writeFrame(liveStreamFrame{Type: "headers", Status: w.status, Headers: cloneHTTPHeader(w.header)}); err != nil {
		return err
	}
	w.headerSent = true
	return nil
}

func (w *liveStreamResponseWriter) end() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.headerSent && w.err == nil {
		if w.status == 0 {
			w.status = http.StatusOK
		}
		if err := w.sendHeadersLocked(); err != nil {
			w.failLocked(err)
		}
	}
	if w.err == nil {
		if err := w.writeFrame(liveStreamFrame{Type: "end"}); err != nil {
			w.failLocked(err)
		}
	}
}

func (w *liveStreamResponseWriter) failLocked(err error) {
	if w.err == nil {
		w.err = err
		w.cancel()
	}
}

func (w *liveStreamResponseWriter) writeFrame(frame liveStreamFrame) error {
	_ = w.conn.SetWriteDeadline(time.Now().Add(liveStreamWriteTimeout))
	return w.conn.WriteJSON(frame)
}

func cloneHTTPHeader(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for key, values := range h {
		switch strings.ToLower(key) {
		case "set-cookie", "connection", "transfer-encoding", "upgrade", "content-length":
			continue
		}
		if len(values) > 0 {
			out[key] = strings.Join(values, ", ")
		}
	}
	return out
}

var _ http.ResponseWriter = (*liveStreamResponseWriter)(nil)
var _ http.Flusher = (*liveStreamResponseWriter)(nil)
var _ interface{ FlushError() error } = (*liveStreamResponseWriter)(nil)
