package video_api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// HandleSuggestShowSegments morphs the chapters panel with suggest_show_segments.
// It does not cut, render, or write markers.
func HandleSuggestShowSegments(sm *auth.SessionManager, dbc *db.DatabaseConnection) echo.HandlerFunc {
	return func(c echo.Context) error {
		userID, _, err := common.RequireSessionUser(c, sm)
		if err != nil {
			return err
		}
		videoID, err := common.RequireUUIDParam(c, "id")
		if err != nil {
			return err
		}
		if dbc == nil || dbc.Pool == nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "database unavailable")
		}
		ctx := c.Request().Context()
		if _, err = common.RequireVideo(c, dbc.Queries(ctx), videoID, plugin.ActionVideoRead); err != nil {
			return err
		}
		items, note := suggestShowSegments(ctx, dbc, userID, videoID)
		sse := datastar.NewSSE(c.Response().Writer, c.Request())
		return sse.PatchElementTempl(templates.VideoChaptersPanelResult(videoID.String(), items, note), datastar.WithSelectorID(templates.VideoChaptersPanelID))
	}
}

func suggestShowSegments(ctx context.Context, dbc *db.DatabaseConnection, userID, videoID pgtype.UUID) ([]templates.SegmentSuggestion, string) {
	text, err := callSuggestionTool(ctx, dbc, userID, "suggest_show_segments", map[string]any{
		"video_id": videoID.String(),
	})
	if err != nil {
		slog.Warn("suggest show segments", "error", err, "video_id", videoID.String())
		return nil, suggestionMessage(err)
	}
	items, coverage, err := showSegmentsFromTool(text)
	if err != nil {
		slog.Warn("suggest show segments", "error", err, "video_id", videoID.String())
		return nil, suggestionMessage(err)
	}
	if len(items) == 0 && coverage == "" {
		coverage = "No talk, music, lyrics, credits, or ad reads in this transcript."
	}
	if len(items) > 0 {
		coverage = ""
	}
	return items, coverage
}

func showSegmentsFromTool(text string) ([]templates.SegmentSuggestion, string, error) {
	var payload struct {
		Labels []struct {
			Start float64 `json:"start"`
			End   float64 `json:"end"`
			Kind  string  `json:"kind"`
		} `json:"labels"`
		Coverage string `json:"coverage"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		return nil, "", err
	}
	items := make([]templates.SegmentSuggestion, 0, len(payload.Labels))
	for _, label := range payload.Labels {
		if label.End <= label.Start {
			continue
		}
		kind := strings.TrimSpace(label.Kind)
		switch kind {
		case "talk", "music", "lyrics", "credits", "ad_read":
		default:
			continue
		}
		items = append(items, templates.SegmentSuggestion{Start: label.Start, End: label.End, Kind: kind})
	}
	return items, strings.TrimSpace(payload.Coverage), nil
}
