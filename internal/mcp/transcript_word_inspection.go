package mcp

import (
	"context"
	"fmt"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
)

type inspectTranscriptWordTimingsArgs struct {
	VideoID string `json:"video_id" jsonschema:"Archived video UUID."`
}

func inspectTranscriptWordTimings(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *inspectTranscriptWordTimingsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *inspectTranscriptWordTimingsArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		id, err := parseUUID(in.VideoID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid video_id")
		}
		rows, err := transcription.InspectWordTimings(ctx, dbc, id)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"video_id": uuidString(id), "transcripts": rows})
	}
}
