package mcp

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/thumbs"
)

func attachSourceSpans(ctx context.Context, dbc *db.DatabaseConnection, project pgtype.UUID, payload map[string]any) error {
	if dbc == nil || payload == nil {
		return nil
	}
	rows, err := dbc.Queries(ctx).ListStitchSourceSpans(ctx, project)
	if err != nil {
		return err
	}
	spans := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		spans = append(spans, map[string]any{"video_id": uuidString(row.VideoID), "coverage": row.Coverage})
	}
	payload["source_spans"] = spans
	return nil
}

func stitchToolRefusal(err error) (*mcpsdk.CallToolResult, any, error, bool) {
	if err == nil {
		return nil, nil, nil, false
	}
	if state, action, message, ok := stitch.Refusal(err); ok {
		result, data, callErr := jsonResult(map[string]any{
			"state":          state,
			"allowed_action": action,
			"retryable":      false,
			"message":        message,
		})
		return result, data, callErr, true
	}
	var same *stitch.SameWorkError
	if errors.As(err, &same) {
		result, data, callErr := jsonResult(map[string]any{
			"state":            same.State,
			"allowed_action":   same.AllowedAction(),
			"retryable":        false,
			"message":          same.Error(),
			"project_id":       uuidString(same.ProjectID),
			"youtube_video_id": same.YouTubeID,
			"overlap_us":       same.OverlapUS,
			"start_us":         same.StartUS,
			"end_us":           same.EndUS,
		})
		return result, data, callErr, true
	}
	return nil, nil, nil, false
}

func coverHoldResult(err error) (*mcpsdk.CallToolResult, any, error, bool) {
	var hold *thumbs.CoverHold
	if !errors.As(err, &hold) {
		return nil, nil, nil, false
	}
	body := map[string]any{
		"state":          hold.State,
		"allowed_action": hold.AllowedAction,
		"retryable":      false,
		"message":        hold.Error(),
	}
	if hold.Check != "" {
		body["check"] = hold.Check
	}
	result, data, callErr := jsonResult(body)
	return result, data, callErr, true
}
