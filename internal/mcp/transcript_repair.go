package mcp

import (
	"context"
	"fmt"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
)

type repairTranscriptWordsArgs struct {
	VideoID string `json:"video_id,omitempty" jsonschema:"Archived video UUID. Choose a video or set all to true."`
	All     bool   `json:"all,omitempty" jsonschema:"Queue every video missing word timing; administrator only."`
	DryRun  *bool  `json:"dry_run,omitempty" jsonschema:"Defaults true. Set false to queue repair for missing times."`
}

func repairTranscriptWords(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *repairTranscriptWordsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *repairTranscriptWordsArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil {
			in = &repairTranscriptWordsArgs{}
		}
		dry := dryRunOn(in.DryRun)
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		target, err := transcription.ParseBackfillTarget(in.VideoID, in.All)
		if err != nil {
			return nil, nil, err
		}
		if !dry {
			if err := requireWrite(ctx); err != nil {
				return nil, nil, err
			}
		}
		if dbc == nil || dbc.Pool == nil {
			return nil, nil, fmt.Errorf("database unavailable")
		}
		q := dbc.Queries(ctx)
		if target.All {
			admin, err := q.TranscriptRepairRepairTranscriptWords(ctx, tok.UserID)
			if err != nil {
				return nil, nil, err
			}
			if !admin {
				return nil, nil, fmt.Errorf("all missing videos requires administrator access")
			}
		} else if err := requireWorkspaceVideo(ctx, q, target.VideoID); err != nil {
			return nil, nil, err
		}
		var result transcription.BackfillResult
		if dry {
			result, err = transcription.PreviewWordTimingBackfill(ctx, dbc, target)
		} else {
			result, err = transcription.QueueWordTimingBackfill(ctx, dbc, target)
		}
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"dry_run": dry, "checked": result.Checked, "videos": result.Videos})
	}
}
