package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/transcription"
)

type alignTranscriptWordsArgs struct {
	VideoID   string   `json:"video_id,omitempty" jsonschema:"Archived video UUID. Required when project_id is omitted."`
	ProjectID string   `json:"project_id,omitempty" jsonschema:"Captionless Stitch project. Aligns only the source ranges that project plays."`
	Start     *float64 `json:"start,omitempty" jsonschema:"Optional source range start, in seconds."`
	End       *float64 `json:"end,omitempty" jsonschema:"Optional source range end, in seconds."`
	DryRun    *bool    `json:"dry_run,omitempty" jsonschema:"Defaults true. Set false to repair missing word times in the selected ranges."`
}

func registerAlignTranscriptTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "align_transcript_words",
		Description: "Inspect source ranges for a transcript. No project caption is required. video_id selects one archived video; project_id selects the source ranges that Stitch plays. Optional start and end bound a video range in seconds. dry_run defaults to true and returns the ranges without checking or changing word timing. Set dry_run false to queue gap-only repair and return its job ID. This does not queue Whisper.",
	}, alignTranscriptWords(dbc))
}

func alignTranscriptWords(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *alignTranscriptWordsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *alignTranscriptWordsArgs) (*mcpsdk.CallToolResult, any, error) {
		if in == nil {
			in = &alignTranscriptWordsArgs{}
		}
		dry := dryRunOn(in.DryRun)
		if tokenFrom(ctx) == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if !dry {
			if err := requireWrite(ctx); err != nil {
				return nil, nil, err
			}
		}
		ranges, err := alignRequestRanges(ctx, dbc, in)
		if err != nil {
			return nil, nil, err
		}
		out := make([]alignQueuedJob, 0, len(ranges))
		for _, span := range ranges {
			item := alignQueuedJob{VideoID: span.video, Start: span.start, End: span.end, Status: "range_only"}
			if !dry {
				if dbc == nil || dbc.Pool == nil {
					return nil, nil, fmt.Errorf("database unavailable")
				}
				if err := requireWorkspaceVideo(ctx, dbc.Queries(ctx), span.id); err != nil {
					return nil, nil, err
				}
				var start, end *float64
				if span.end > span.start {
					start, end = &span.start, &span.end
				}
				job, err := transcription.RequestWordTiming(ctx, dbc.Queries(ctx), span.id, start, end, true)
				if err != nil {
					return nil, nil, err
				}
				item.JobID, item.Status = uuidString(job.ID), job.Status
			}
			out = append(out, item)
		}
		return jsonResult(map[string]any{"dry_run": dry, "jobs": out})
	}
}

type alignQueuedJob struct {
	JobID string `json:"job_id,omitempty"`

	VideoID string  `json:"video_id"`
	Start   float64 `json:"start,omitempty"`
	End     float64 `json:"end,omitempty"`
	Status  string  `json:"status"`
}

type alignSpan struct {
	id         pgtype.UUID
	video      string
	start, end float64
}

func alignRequestRanges(ctx context.Context, dbc *db.DatabaseConnection, in *alignTranscriptWordsArgs) ([]alignSpan, error) {
	if strings.TrimSpace(in.ProjectID) != "" {
		if tokenFrom(ctx) == nil {
			return nil, fmt.Errorf("authentication required")
		}
		project, err := parseUUID(in.ProjectID)
		if err != nil {
			return nil, fmt.Errorf("invalid project_id")
		}
		if dbc == nil || dbc.Pool == nil {
			return nil, fmt.Errorf("database unavailable")
		}
		snap, err := stitch.NewStore(dbc).Get(ctx, tokenFrom(ctx).UserID, project)
		if err != nil {
			return nil, err
		}
		var spans []alignSpan
		for video, windows := range stitch.AlignmentRanges(snap.Document) {
			id, err := parseUUID(video)
			if err != nil {
				return nil, fmt.Errorf("invalid video id on project")
			}
			for _, window := range windows {
				spans = append(spans, alignSpan{id: id, video: video, start: window[0], end: window[1]})
			}
		}
		if len(spans) == 0 {
			return nil, fmt.Errorf("project has no source audio")
		}
		return spans, nil
	}
	if strings.TrimSpace(in.VideoID) == "" {
		return nil, fmt.Errorf("video_id or project_id is required")
	}
	id, err := parseUUID(in.VideoID)
	if err != nil {
		return nil, fmt.Errorf("invalid video_id")
	}
	span := alignSpan{id: id, video: uuidString(id)}
	if in.Start != nil {
		span.start = *in.Start
	}
	if in.End != nil {
		span.end = *in.End
	}
	if (in.Start == nil) != (in.End == nil) || (in.End != nil && (*in.Start < 0 || *in.End <= *in.Start)) {
		if in.Start != nil || in.End != nil {
			return nil, fmt.Errorf("end must be greater than start")
		}
	}
	return []alignSpan{span}, nil
}
