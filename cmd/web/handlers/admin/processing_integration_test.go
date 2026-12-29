//go:build integration

package admin

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

func TestProcessingQueueLoadsWhileCoverageIsUnavailable(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	gate, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback(ctx)
	if _, err := gate.Exec(ctx, "LOCK TABLE video_transcripts IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	sm := auth.NewSessionManager("processing-integration-fixture")
	login := httptest.NewRecorder()
	if err := sm.SaveSession(login, httptest.NewRequest(http.MethodGet, "/", nil), "11111111-1111-1111-1111-111111111111", "fixture", auth.AccessAdmin); err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	e.GET("/admin/processing", HandleProcessingPage(sm))
	e.GET("/admin/processing/live", HandleProcessingLive(sm, dbc))
	e.GET("/admin/processing/coverage", HandleProcessingCoverage(sm, dbc))
	server := httptest.NewServer(e)
	defer server.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	get := func(path string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(login.Result().Cookies()[0])
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s returned %s", path, res.Status)
		}
		return res
	}
	page, err := io.ReadAll(get("/admin/processing").Body)
	if err != nil || !strings.Contains(string(page), "Loading queue status") {
		t.Fatalf("initial queue shell unavailable: %v", err)
	}
	live := get("/admin/processing/live")
	defer live.Body.Close()
	scanner := bufio.NewScanner(live.Body)
	for scanner.Scan() && !strings.Contains(scanner.Text(), "processing-overview") {
	}
	if !strings.Contains(scanner.Text(), "processing-overview") {
		t.Fatalf("queue did not arrive while caption data was locked: %v", scanner.Err())
	}
	if err := gate.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	coverage, err := io.ReadAll(get("/admin/processing/coverage").Body)
	if err != nil || !strings.Contains(string(coverage), "Archive captions ·") {
		t.Fatalf("archive coverage patch unavailable: %v", err)
	}
}
