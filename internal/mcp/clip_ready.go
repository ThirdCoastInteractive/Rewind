package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
)

func registerClipReadyTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_new_videos",
		Description: "Videos whose file landed after since (RFC3339). Optional creator_id matches the channel creator or the show. show is a show creator UUID or name and matches the channel creator or the video show, the same rows as creator_id. An unknown show is an error. cursor is an opaque keyset from next_cursor and aliases after_id; an invalid cursor is an error. after_id continues a full page when since is that row's created_at. Each row includes ready_for_clipping, transcript_status, word_timings_complete, context_windows_ready, face_data_available and ready_to_clip. Set ready_to_clip=true to require playable media and all these inputs. Returns next_cursor and total before the live readiness filter. limit defaults to 50 and caps at 500. Read-only.",
	}, listNewVideos(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_ready_episodes",
		Description: "Episodes that finished a successful download and complete word-timed transcription after since (RFC3339). Returns the episode.ready domain-event payload. after_id continues a full page; has_more is true when another event exists. At most 100. Read-only.",
	}, listReadyEpisodes(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_video_readiness",
		Description: "Status of transcript, optional audio_events, and diarize for one video, plus ready_for_clipping. Sound-event analysis is optional and never blocks speaker detection or clipping. Speaker detection is required for clipping only when enabled and requested by the creator. A transcript is always required. ready_for_clipping is false unless context windows cover at least 95% of the transcript. cause is context_windows_missing or context_windows_partial when that is why it is not ready. speakers reports status, job_id, error, and failed_at. Read-only.",
	}, getVideoReadiness(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_events",
		Description: "Domain events after since (RFC3339): episode.ready, video.created, video.download_failed, job.completed, job.failed, video.ready_for_clipping, stitch.project_created, stitch.project_updated, stitch.review_submitted, stitch.review_sent_back, stitch.review_approved, stitch.review_dropped, stitch.review_returned, stitch.review_withdrawn, stitch.review_reopened, stitch.review_revised, stitch.review_unlocked, export.completed, export.failed, live.started, live.ended, youtube.published, and youtube.failed, plus moment.*, topic.*, and wiki.distill. Review events include project_id, title, review_status, revision, and summary. Sent back, dropped, returned, reopened, revised, and unlocked include review_note. Submitted again includes review_response. Withdrawn means an agent pulled its own submission. Reopened means the cover put an approved project back in review. Revised means a newer revision cleared upload approval. Calendar, series, occurrence, and feedback activity stays on the calendar and is not listed here. types filters the list; empty or * returns every type. after_id continues a full page with the last event id and its created_at as since. has_more is true when another event exists past this page. At most 100. Read-only.",
	}, listEvents(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "update_creator_analysis",
		Description: "Administrator only: set auto_analyze, priority (1-1000, lower runs first), and analyses (transcribe, audio_events, diarize) on one creator. A new file from that creator, or from a video whose show is that creator, uses these defaults. Requires mcp:write.",
	}, updateCreatorAnalysis(dbc))
}

type listNewVideosArgs struct {
	ReadyToClip *bool  `json:"ready_to_clip,omitempty" jsonschema:"Filter by playable media with complete word timings, ready transcript and context, creator-required analyses and face data. Total counts all matching ingests before this live filter."`
	Since       string `json:"since" jsonschema:"RFC3339 timestamp. Returns videos archived after this."`
	CreatorID   string `json:"creator_id,omitempty" jsonschema:"Optional creator UUID. Matches the channel creator or the show."`
	Show        string `json:"show,omitempty" jsonschema:"Optional show creator UUID or exact creator name. Matches the channel creator or the video show. Unknown shows are an error."`
	AfterID     string `json:"after_id,omitempty" jsonschema:"Last video_id from a full page. Pass that row's created_at as since. cursor is the opaque form of this keyset."`
	Cursor      string `json:"cursor,omitempty" jsonschema:"Opaque keyset from next_cursor. Aliases after_id. An invalid cursor is an error."`
	Limit       int32  `json:"limit,omitempty" jsonschema:"Page size. Default 50. Maximum 500."`
}

type listEventsArgs struct {
	Since   string   `json:"since" jsonschema:"RFC3339 timestamp. Returns events created after this."`
	Types   []string `json:"types,omitempty" jsonschema:"Optional event types. Empty or * returns every type."`
	AfterID string   `json:"after_id,omitempty" jsonschema:"Last event id from a full page. Pass that event's created_at as since."`
	Limit   int32    `json:"limit,omitempty" jsonschema:"Page size, 1-100. Default 100."`
}

type listReadyEpisodesArgs struct {
	Since   string `json:"since" jsonschema:"RFC3339 timestamp. Returns ready episodes after this."`
	AfterID string `json:"after_id,omitempty" jsonschema:"Last event id from a full page. Pass that event's created_at as since."`
	Limit   int32  `json:"limit,omitempty" jsonschema:"Page size, 1-100. Default 100."`
}

type updateCreatorAnalysisArgs struct {
	CreatorID   string   `json:"creator_id" jsonschema:"Creator UUID"`
	AutoAnalyze *bool    `json:"auto_analyze,omitempty" jsonschema:"Queue the selected analyses when a new file lands."`
	Priority    *int32   `json:"priority,omitempty" jsonschema:"Queue priority from 1 to 1000. Lower numbers run first. 40 is a just-landed file."`
	Analyses    []string `json:"analyses,omitempty" jsonschema:"transcribe, audio_events, and diarize. Omitted leaves the current list."`
}

func listNewVideos(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listNewVideosArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *listNewVideosArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("since is required")
		}
		since, err := parseEventTime(args.Since)
		if err != nil {
			return nil, nil, err
		}
		if err = requireClipDB(dbc); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		showID := ""
		if strings.TrimSpace(args.Show) != "" {
			showID, err = resolveShowCreator(ctx, q, args.Show)
			if err != nil {
				return nil, nil, err
			}
		}
		page, err := clipready.ListNewVideosFiltered(ctx, q, since, args.AfterID, args.Cursor, args.CreatorID, showID, args.Limit, args.ReadyToClip)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(newVideosPayload(page.Videos, page.NextCursor, page.Total))
	}
}

func listReadyEpisodes(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listReadyEpisodesArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *listReadyEpisodesArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("since is required")
		}
		since, err := parseEventTime(args.Since)
		if err != nil {
			return nil, nil, err
		}
		if err = requireClipDB(dbc); err != nil {
			return nil, nil, err
		}
		events, hasMore, err := clipready.ListEvents(ctx, dbc.Queries(ctx), since, args.AfterID, []string{clipready.EventEpisodeReady}, args.Limit)
		if err != nil {
			return nil, nil, err
		}
		if events == nil {
			events = []clipready.Event{}
		}
		return jsonResult(map[string]any{"episodes": events, "has_more": hasMore})
	}
}

func getVideoReadiness(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *videoIDArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *videoIDArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("video_id is required")
		}
		id, err := parseUUID(args.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireClipDB(dbc); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		if err = requireWorkspaceVideo(ctx, q, id); err != nil {
			return nil, nil, err
		}
		ready, err := clipready.Assess(ctx, q, id)
		if err != nil {
			return nil, nil, err
		}
		quality := transcription.Quality{Flag: "low_coverage"}
		tr, terr := q.GetVideoTranscript(ctx, id)
		if terr != nil && !errors.Is(terr, pgx.ErrNoRows) {
			return nil, nil, terr
		}
		if terr == nil && tr != nil {
			quality = transcription.MeasureQuality(tr.Cues, tr.Coverage, ready.DurationS, tr.Source)
		}
		holdRaw, holdErr := loadHoldRaw(ctx, dbc, id)
		if holdErr != nil && holdErr.Error() != "video not found" {
			return nil, nil, holdErr
		}
		extra := map[string]any{}
		var assets map[string]any
		if video, videoErr := q.GetVideoByID(ctx, id); videoErr == nil && video != nil {
			assets = map[string]any(video.AssetsStatus)
		}
		AttachAutomationHold(extra, holdRaw, assets)
		return jsonResult(struct {
			clipready.Readiness
			TranscriptQuality transcription.Quality `json:"transcript_quality"`
			Speakers          map[string]any        `json:"speakers"`
			AutomationHold    any                   `json:"automation_hold"`
			AssetAttempts     any                   `json:"asset_attempts"`
		}{
			Readiness:         ready,
			TranscriptQuality: quality,
			Speakers:          SpeakerReadiness(ctx, q, id),
			AutomationHold:    extra["automation_hold"],
			AssetAttempts:     extra["asset_attempts"],
		})
	}
}

func newVideosPayload(videos []clipready.NewVideo, next string, total int) map[string]any {
	var cursor any
	if next != "" {
		cursor = next
	}
	if videos == nil {
		videos = []clipready.NewVideo{}
	}
	return map[string]any{
		"videos":      videos,
		"next_cursor": cursor,
		"total":       total,
	}
}

func listEvents(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listEventsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *listEventsArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			return nil, nil, fmt.Errorf("since is required")
		}
		since, err := parseEventTime(args.Since)
		if err != nil {
			return nil, nil, err
		}
		if err = requireClipDB(dbc); err != nil {
			return nil, nil, err
		}
		rows, hasMore, err := clipready.ListEvents(ctx, dbc.Queries(ctx), since, args.AfterID, args.Types, args.Limit)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"events": rows, "has_more": hasMore})
	}
}

func updateCreatorAnalysis(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *updateCreatorAnalysisArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *updateCreatorAnalysisArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		token := tokenFrom(ctx)
		if token == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if err := runtimecfg.RequireAdmin(ctx, dbc, token.UserID); err != nil {
			return nil, nil, err
		}
		if args == nil || strings.TrimSpace(args.CreatorID) == "" {
			return nil, nil, fmt.Errorf("creator_id is required")
		}
		if args.AutoAnalyze == nil && args.Priority == nil && args.Analyses == nil {
			return nil, nil, fmt.Errorf("set auto_analyze, priority, or analyses")
		}
		id, err := parseUUID(args.CreatorID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireClipDB(dbc); err != nil {
			return nil, nil, err
		}
		q := dbc.Queries(ctx)
		creator, err := q.GetCreator(ctx, id)
		if err != nil || creator == nil {
			return nil, nil, fmt.Errorf("creator not found")
		}
		auto := creator.AutoAnalyze
		if args.AutoAnalyze != nil {
			auto = *args.AutoAnalyze
		}
		priority := creator.AnalyzePriority
		if args.Priority != nil {
			if err = clipready.ValidatePriority(*args.Priority); err != nil {
				return nil, nil, err
			}
			priority = *args.Priority
		}
		analyses := creator.Analyses
		if args.Analyses != nil {
			analyses, err = clipready.NormalizeAnalyses(args.Analyses)
			if err != nil {
				return nil, nil, err
			}
		}
		if len(analyses) == 0 {
			analyses = clipready.KnownAnalyses()
		}
		row, err := q.UpdateCreatorAnalysis(ctx, &db.UpdateCreatorAnalysisParams{
			AutoAnalyze:     auto,
			AnalyzePriority: priority,
			Analyses:        analyses,
			ID:              id,
		})
		if err != nil || row == nil {
			return nil, nil, fmt.Errorf("creator not found")
		}
		return jsonResult(map[string]any{
			"creator_id":       uuidString(row.ID),
			"auto_analyze":     row.AutoAnalyze,
			"analyze_priority": row.AnalyzePriority,
			"analyses":         row.Analyses,
		})
	}
}

// showCreatorLookup loads a creator by id or case-insensitive name.
type showCreatorLookup interface {
	GetCreator(ctx context.Context, id pgtype.UUID) (*db.Creator, error)
	GetCreatorByNameCI(ctx context.Context, name string) (*db.Creator, error)
}

func resolveShowCreator(ctx context.Context, q showCreatorLookup, show string) (string, error) {
	show = strings.TrimSpace(show)
	if id, err := parseUUID(show); err == nil {
		creator, err := q.GetCreator(ctx, id)
		if err != nil || creator == nil {
			return "", fmt.Errorf("show not found")
		}
		return uuidString(creator.ID), nil
	}
	creator, err := q.GetCreatorByNameCI(ctx, show)
	if err != nil || creator == nil {
		return "", fmt.Errorf("show not found")
	}
	return uuidString(creator.ID), nil
}

func parseEventTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, fmt.Errorf("since is required")
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts, nil
	}
	ts, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("since must be RFC3339")
	}
	return ts, nil
}

func requireClipDB(dbc *db.DatabaseConnection) error {
	if dbc == nil {
		return fmt.Errorf("database is required")
	}
	return nil
}
