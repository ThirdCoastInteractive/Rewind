package mcp

import (
	"context"
	"fmt"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/pkg/plugin"
)

type rediarizeArgs struct {
	VideoID     string `json:"video_id" jsonschema:"Archived video UUID"`
	MaxSpeakers int    `json:"max_speakers,omitempty" jsonschema:"Speaker cap from 1 to 20. Omitted or 0 uses 20. Values outside 1..20 are clamped."`
	DryRun      bool   `json:"dry_run,omitempty" jsonschema:"Check the same preconditions and do not write"`
}

type rediarizeLoaded struct {
	Video *db.Video
	Path  string
	Jobs  []*db.MlJob
}

type rediarizeLoad func(context.Context, *db.DatabaseConnection, string) (rediarizeLoaded, error)

type rediarizeEnqueue func(context.Context, *db.Queries, string, string, int) error

// registerRediarizeTools adds rediarize. The parent wires it into NewServer.
func registerRediarizeTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "rediarize",
		Description: "Queue speaker detection again for one archived video. max_speakers is optional, clamped to 1..20, and defaults to 20. An unknown video or a metadata-only video is not found. Requires mcp:write. dry_run returns would_enqueue and does not write. If a diarize job is already queued or processing, this reports that work is already queued and does not insert another job.",
	}, rediarize(dbc))
}

func rediarize(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *rediarizeArgs) (*mcpsdk.CallToolResult, any, error) {
	return runRediarize(dbc, nil, nil)
}

func runRediarize(dbc *db.DatabaseConnection, load rediarizeLoad, enqueue rediarizeEnqueue) func(context.Context, *mcpsdk.CallToolRequest, *rediarizeArgs) (*mcpsdk.CallToolResult, any, error) {
	if load == nil {
		load = loadRediarizeVideo
	}
	if enqueue == nil {
		enqueue = diarize.EnqueueAgainWithMax
	}
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *rediarizeArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		maxSpeakers := clampRediarizeSpeakers(in.MaxSpeakers)
		loaded, err := load(ctx, dbc, in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		video := loaded.Video
		if video == nil || !video.ID.Valid || video.Media == "metadata" {
			return nil, nil, fmt.Errorf("video not found")
		}
		if diarizeWorkQueued(loaded.Jobs) {
			return nil, nil, fmt.Errorf("work is already queued")
		}
		path := strings.TrimSpace(loaded.Path)
		if path == "" && video.VideoPath != nil {
			path = strings.TrimSpace(*video.VideoPath)
		}
		if path == "" {
			return nil, nil, fmt.Errorf("no video file to scan for speakers")
		}
		if !diarize.Enabled(ctx) {
			return nil, nil, fmt.Errorf("speaker detection is turned off")
		}
		if err = requireMLPlugin(true); err != nil {
			return nil, nil, err
		}
		if in.DryRun {
			return jsonResult(dryRunBody(wouldEnqueue, map[string]any{
				"video_id":     uuidString(video.ID),
				"kind":         plugin.KindDiarize,
				"max_speakers": maxSpeakers,
			}))
		}
		var q *db.Queries
		if dbc != nil {
			q = dbc.Queries(ctx)
		}
		if q == nil {
			return nil, nil, fmt.Errorf("video %s: database unavailable", uuidString(video.ID))
		}
		if err = enqueue(ctx, q, uuidString(video.ID), path, maxSpeakers); err != nil {
			return nil, nil, err
		}
		body, err := queuedKindView(ctx, q, video.ID, plugin.KindDiarize)
		if err != nil {
			return nil, nil, err
		}
		body["max_speakers"] = maxSpeakers
		return jsonResult(body)
	}
}

func loadRediarizeVideo(ctx context.Context, dbc *db.DatabaseConnection, videoID string) (rediarizeLoaded, error) {
	id, err := parseUUID(videoID)
	if err != nil {
		return rediarizeLoaded{}, err
	}
	if dbc == nil || dbc.Pool == nil {
		return rediarizeLoaded{}, fmt.Errorf("database unavailable")
	}
	q := dbc.Queries(ctx)
	video, err := q.GetVideoByID(ctx, id)
	if err != nil {
		if isNoRows(err) {
			return rediarizeLoaded{}, fmt.Errorf("video not found")
		}
		return rediarizeLoaded{}, err
	}
	if video == nil || !video.ID.Valid || video.Media == "metadata" {
		return rediarizeLoaded{}, fmt.Errorf("video not found")
	}
	path := ""
	if video.VideoPath != nil {
		path = strings.TrimSpace(*video.VideoPath)
	}
	jobs, err := q.ListMLJobsForVideo(ctx, id)
	if err != nil {
		return rediarizeLoaded{}, err
	}
	return rediarizeLoaded{Video: video, Path: path, Jobs: jobs}, nil
}

func diarizeWorkQueued(jobs []*db.MlJob) bool {
	for _, job := range jobs {
		if job != nil && job.Kind == plugin.KindDiarize && (job.Status == "queued" || job.Status == "processing") {
			return true
		}
	}
	return false
}

// clampRediarizeSpeakers maps an omitted cap to 20 and keeps every other value inside 1..20.
func clampRediarizeSpeakers(n int) int {
	if n == 0 {
		return diarize.MaxSpeakers
	}
	if n < 1 {
		return 1
	}
	if n > diarize.MaxSpeakers {
		return diarize.MaxSpeakers
	}
	return n
}
