//go:build integration

package integration

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/stitch_api"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchHTTPEventsAuthoritativeProjectSnapshots(t *testing.T) {
	d, owner, project := openStitchTest(t)
	_, foreign, _ := openStitchTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	store := stitch.NewStore(d)
	initial, err := store.Enable(ctx, owner, project)
	if err != nil {
		t.Fatal(err)
	}

	events.Default.Start(ctx, d)
	sm := auth.NewSessionManager("disposable-stitch-events-fixture")
	e := echo.New()
	stitch_api.RegisterEditor(e.Group("/api"), sm, d)
	server := httptest.NewServer(e)
	defer server.Close()

	path := server.URL + "/api/stitch/projects/" + project.String() + "/events"
	openStream := func(user string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if user != "" {
			cookies := httptest.NewRecorder()
			if err := sm.SaveSession(cookies, req, user, user, auth.AccessUser); err != nil {
				t.Fatal(err)
			}
			for _, cookie := range cookies.Result().Cookies() {
				req.AddCookie(cookie)
			}
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	anonymous := openStream("")
	anonymous.Body.Close()
	if anonymous.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous stream status=%d", anonymous.StatusCode)
	}

	var streams []*bufio.Reader
	for _, user := range []string{owner.String(), foreign.String()} {
		resp := openStream(user)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatalf("stream response status=%d content-type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		reader := bufio.NewReader(resp.Body)
		readStitchEventPatch(t, reader, "#stitch-doc-state", fmt.Sprintf("data-revision>%d</span>", initial.Revision))
		streams = append(streams, reader)
	}
	result, err := store.Commit(ctx, owner, project, initial.Revision, "sse-title", stitch.Actor{Kind: "user", ID: owner.String()}, "SSE title", []stitch.Operation{{Type: "set_title", Title: "SSE authoritative"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, reader := range streams {
		readStitchEventPatch(t, reader, "#stitch-doc-state", fmt.Sprintf("data-revision>%d</span>", result.Revision))
		readStitchEventPatch(t, reader, "#stitch-workspace-title", "SSE authoritative")
	}
}

func readStitchEventPatch(t *testing.T, reader *bufio.Reader, selector, content string) {
	t.Helper()
	var eventSelector string
	var matchedElements bool
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("waiting for Datastar patch for %s containing %q: %v", selector, content, err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if eventSelector == selector && matchedElements {
				return
			}
			eventSelector = ""
			matchedElements = false
		} else if value, ok := strings.CutPrefix(line, "data: selector "); ok {
			eventSelector = value
		} else if value, ok := strings.CutPrefix(line, "data: elements "); ok {
			matchedElements = matchedElements || strings.Contains(value, content)
		}
	}
}
