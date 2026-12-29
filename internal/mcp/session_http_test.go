package mcp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"log/slog"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Postgres is not required. These tests drive the vendored streamable HTTP
// handler directly: internal/mcp.Handler needs an authenticated token, and the
// in-flight cases need a tool that blocks until cancel.

func TestStreamableSessionAndInFlightHTTP(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "session-http-test", Version: "0"}, &mcpsdk.ServerOptions{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "block"}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "released"}}}, nil, nil
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "stop"}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ *struct{}) (*mcpsdk.CallToolResult, any, error) {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "stopped"}}}, nil, nil
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "echo"}, func(context.Context, *mcpsdk.CallToolRequest, *struct{}) (*mcpsdk.CallToolResult, any, error) {
		return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "echo-ok"}}}, nil, nil
	})
	handler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return srv }, &mcpsdk.StreamableHTTPOptions{
		JSONResponse:               true,
		DisableLocalhostProtection: true,
		Logger:                     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ts := httptest.NewServer(handler)
	t.Cleanup(func() {
		close(release)
		ts.Close()
	})

	noSession := func(methodBody string) (int, string, http.Header) {
		t.Helper()
		return postMCP(t, ts.URL, "", methodBody)
	}

	status, body, _ := noSession(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if status != http.StatusBadRequest || !strings.Contains(body, "mcp-session-id") {
		t.Fatalf("tools/list without session: status=%d body=%s", status, body)
	}

	status, body, _ = postMCP(t, ts.URL, "missing-session", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if status != http.StatusNotFound {
		t.Fatalf("unknown session: status=%d body=%s", status, body)
	}

	status, body, hdr := noSession(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`)
	sessionID := hdr.Get("Mcp-Session-Id")
	if status != http.StatusOK || sessionID == "" {
		t.Fatalf("initialize: status=%d session=%q body=%s", status, sessionID, body)
	}

	status, _, _ = postMCP(t, ts.URL, sessionID, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if status != http.StatusAccepted {
		t.Fatalf("initialized: status=%d", status)
	}

	req, err := http.NewRequest(http.MethodPost, ts.URL, strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("mcp-session-id", sessionID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	body = string(bodyBytes)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "echo") {
		t.Fatalf("lowercase mcp-session-id: status=%d body=%s", resp.StatusCode, body)
	}

	blockCtx, blockCancel := context.WithCancel(context.Background())
	defer blockCancel()
	blockDone := make(chan struct{})
	go func() {
		defer close(blockDone)
		postMCPContext(t, blockCtx, ts.URL, sessionID, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"block","arguments":{}}}`)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("block tool did not start")
	}
	status, body, _ = postMCP(t, ts.URL, sessionID, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"echo","arguments":{}}}`)
	if status != http.StatusBadRequest || !strings.Contains(body, "duplicate in-flight request ID") {
		t.Fatalf("overlapping id: status=%d body=%s", status, body)
	}
	blockCancel()
	select {
	case <-blockDone:
	case <-time.After(5 * time.Second):
		t.Fatal("blocked call did not finish")
	}

	stopCtx, stopCancel := context.WithCancel(context.Background())
	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		postMCPContext(t, stopCtx, ts.URL, sessionID, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"stop","arguments":{}}}`)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("stop tool did not start")
	}
	stopCancel()
	select {
	case <-stopDone:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled call did not finish")
	}
	// The client returning from a cancelled request does not prove the HTTP
	// server has observed the disconnect yet.
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not observe the cancelled HTTP request")
	}
	status, body, _ = postMCP(t, ts.URL, sessionID, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"echo","arguments":{}}}`)
	if status != http.StatusOK || !strings.Contains(body, "echo-ok") || strings.Contains(body, "duplicate in-flight") {
		t.Fatalf("reuse after cancel: status=%d body=%s", status, body)
	}

	stopCtx, stopCancel = context.WithCancel(context.Background())
	defer stopCancel()
	stopDone = make(chan struct{})
	go func() {
		defer close(stopDone)
		postMCPContext(t, stopCtx, ts.URL, sessionID, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"stop","arguments":{}}}`)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("stop tool did not start for notifications/cancelled")
	}
	status, body, _ = postMCP(t, ts.URL, sessionID, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":9}}`)
	if status != http.StatusAccepted {
		t.Fatalf("notifications/cancelled: status=%d body=%s", status, body)
	}
	status, body, _ = postMCP(t, ts.URL, sessionID, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"echo","arguments":{}}}`)
	if status != http.StatusOK || !strings.Contains(body, "echo-ok") || strings.Contains(body, "duplicate in-flight") {
		t.Fatalf("reuse after notifications/cancelled: status=%d body=%s", status, body)
	}
	stopCancel()
	select {
	case <-stopDone:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled notification call did not finish")
	}
}

func postMCP(t *testing.T, url, sessionID, body string) (int, string, http.Header) {
	t.Helper()
	return postMCPContext(t, context.Background(), url, sessionID, body)
}

func postMCPContext(t *testing.T, ctx context.Context, url, sessionID, body string) (int, string, http.Header) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err().Error(), nil
		}
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(buf), resp.Header.Clone()
}
