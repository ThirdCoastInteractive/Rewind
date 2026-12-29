package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchPreviewRendersCanonicalProjectAndRejectsWrites(t *testing.T) {
	s := &previewServer{}
	handler := s.routes()
	page := httptest.NewRecorder()
	handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/stitch/"+demoProjectID, nil))
	if page.Code != http.StatusOK {
		t.Fatalf("page status %d: %s", page.Code, page.Body.String())
	}
	for _, want := range []string{
		`data-readonly="true"`, `data-duration-us="60000000"`,
		`id="stitch-timeline-segment-seg-1"`, `id="stitch-timeline-segment-seg-2"`,
		`id="stitch-live-segment-seg-1"`, `id="stitch-live-segment-seg-2"`,
		`Opening and promise`, `Studio walkthrough`, `data-timeline-revision="7"`,
	} {
		if !strings.Contains(page.Body.String(), want) {
			t.Errorf("rendered preview missing %s", want)
		}
	}
	document := httptest.NewRecorder()
	handler.ServeHTTP(document, httptest.NewRequest(http.MethodGet, "/api/stitch/projects/"+demoProjectID+"/document", nil))
	var snapshot stitch.Snapshot
	if err := json.Unmarshal(document.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	timeline, err := stitch.ProjectTimeline(snapshot.Document, nil)
	if err != nil || len(timeline.Segments) != 2 || timeline.DurationUS != 60_000_000 || snapshot.Revision != 7 {
		t.Fatalf("invalid document response: %+v %v", timeline, err)
	}
	write := httptest.NewRecorder()
	handler.ServeHTTP(write, httptest.NewRequest(http.MethodPost, "/api/stitch/projects/"+demoProjectID+"/document", strings.NewReader(`{}`)))
	if write.Code != http.StatusMethodNotAllowed {
		t.Fatalf("preview accepted write: %d", write.Code)
	}
}

func TestPreviewEventsSupportsHTTPAndSocket(t *testing.T) {
	s := &previewServer{}
	server := httptest.NewServer(s.routes())
	defer server.Close()
	path := "/api/stitch/projects/" + demoProjectID + "/events"
	t.Run("SSE stays connected until canceled", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatal(response.Header)
		}
		line, err := bufio.NewReader(response.Body).ReadString('\n')
		if err != nil || line != ": read-only marketing preview\n" {
			t.Fatalf("first SSE event %q: %v", line, err)
		}
	})
	t.Run("local HTTP socket uses current wire protocol", func(t *testing.T) {
		dialer := websocket.Dialer{Subprotocols: []string{previewStreamProtocol}, HandshakeTimeout: 3 * time.Second}
		conn, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+path, http.Header{"Origin": {server.URL}})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if err := conn.WriteJSON(map[string]any{"type": "request", "headers": map[string]string{"accept": "text/event-stream"}}); err != nil {
			t.Fatal(err)
		}
		var headers struct {
			Type    string            `json:"type"`
			Status  int               `json:"status"`
			Headers map[string]string `json:"headers"`
		}
		if err := conn.ReadJSON(&headers); err != nil || headers.Type != "headers" || headers.Status != http.StatusOK || headers.Headers["content-type"] != "text/event-stream" {
			t.Fatalf("headers %+v: %v", headers, err)
		}
		var frame map[string]string
		if err := conn.ReadJSON(&frame); err != nil || frame["type"] != "data" || frame["data"] != ": read-only marketing preview\n\n" {
			t.Fatalf("frame %+v: %v", frame, err)
		}
	})
	t.Run("cross-origin socket refused", func(t *testing.T) {
		dialer := websocket.Dialer{Subprotocols: []string{previewStreamProtocol}, HandshakeTimeout: 3 * time.Second}
		conn, response, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+path, http.Header{"Origin": {"http://unrelated.example"}})
		if conn != nil {
			conn.Close()
		}
		if response != nil {
			defer response.Body.Close()
		}
		if err == nil || response == nil || response.StatusCode != http.StatusForbidden {
			t.Fatalf("cross-origin status: %v %v", response, err)
		}
	})
}
