//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/api/video_api"
	"thirdcoast.systems/rewind/internal/mcp"
)

func TestWatchFlagsReachAgents(t *testing.T) {
	ctx := context.Background()
	dbc, viewer, _ := stitchRenderDedupeDB(t, ctx)
	video := insertCreatorTestVideo(t, dbc, viewer, pgtype.UUID{}, "watch fixture", 120, 100)
	sm := auth.NewSessionManager("watch-flag-test")
	login := httptest.NewRecorder()
	if err := sm.SaveSession(login, httptest.NewRequest("GET", "/", nil), viewer.String(), "viewer", auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	e.POST("/api/videos/:id/markers", video_api.HandleMarkersUpdate(sm, dbc))
	for _, body := range []string{
		`{"timestamp":2,"title":"Ordinary marker"}`,
		`{"timestamp":12.75,"flag_for_review":true}`,
		`{"timestamp":34,"duration":7.5,"flag_for_review":true}`,
	} {
		req := httptest.NewRequest("POST", "/api/videos/"+video.String()+"/markers", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(login.Result().Cookies()[0])
		response := httptest.NewRecorder()
		e.ServeHTTP(response, req)
		if response.Code != http.StatusOK {
			t.Fatalf("save %s: %d %s", body, response.Code, response.Body.String())
		}
	}
	session, err := mcp.LocalSession(ctx, dbc, viewer)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, args := range []map[string]any{{}, {"video_id": video.String()}} {
		result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: "list_flagged_moments", Arguments: args})
		if err != nil || result.IsError {
			t.Fatalf("read flags: %v, %+v", err, result)
		}
		var flags []struct {
			Start   float64
			End     *float64
			VideoID string `json:"video_id"`
			Flagged bool   `json:"flagged_for_review"`
		}
		if err := json.Unmarshal([]byte(result.Content[0].(*mcpsdk.TextContent).Text), &flags); err != nil {
			t.Fatal(err)
		}
		if len(flags) != 2 || flags[0].Start != 34 || flags[0].End == nil || *flags[0].End != 41.5 ||
			flags[1].Start != 12.75 || flags[1].End != nil || flags[0].VideoID != video.String() || !flags[0].Flagged || !flags[1].Flagged {
			t.Fatalf("unexpected flags: %+v", flags)
		}
	}
}
