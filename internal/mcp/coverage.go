package mcp

import (
	"context"
	"errors"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/clipcoverage"
	"thirdcoast.systems/rewind/internal/db"
)

type coverageArgs struct {
	VideoID string `json:"video_id"`
}
type backlogArgs struct {
	Channel  string  `json:"channel"`
	Min      float64 `json:"min_uncovered_pct,omitempty" jsonschema:"Minimum fraction of playable time still available as a percentage from 0 to 100."`
	Offset   int     `json:"offset,omitempty"`
	PageSize int     `json:"page_size,omitempty" jsonschema:"Episodes scanned per page before filtering. Default 20, maximum 50."`
}
type momentArgs struct {
	VideoID        string `json:"video_id,omitempty"`
	Channel        string `json:"channel,omitempty"`
	Format         string `json:"format,omitempty" jsonschema:"short (default) or long"`
	ExcludeCovered *bool  `json:"exclude_covered,omitempty" jsonschema:"Exclude published, review and draft cuts. Defaults to true."`
	ExcludeAds     *bool  `json:"exclude_ads,omitempty" jsonschema:"Exclude detected ad reads and bumpers. Defaults to true."`
	Offset         int    `json:"offset,omitempty"`
	PageSize       int    `json:"page_size,omitempty"`
	Limit          int    `json:"limit,omitempty" jsonschema:"Ranked candidates per page. Default 20, maximum 100."`
}
type topicArgs struct {
	Channel  string `json:"channel"`
	Topic    string `json:"topic" jsonschema:"Phrase to match in transcripts, titles, summaries and context topics, ignoring case."`
	Offset   int    `json:"offset,omitempty"`
	PageSize int    `json:"page_size,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

func registerCoverageTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_video_coverage", Description: "Map one recording in source seconds. Returns exact uncovered [start,end) gaps, overlapping published, in_review, draft, dropped/archived blocks with available reasons, detected ad reads, bumpers, processing exclusions and active claims."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *coverageArgs) (*mcpsdk.CallToolResult, any, error) {
		return coveragePage(ctx, dbc, momentArgs{VideoID: a.VideoID}, "", 0)
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_unclipped_backlog", Description: "List channel episodes with remaining usable footage, exact gaps and labeled blocks in source seconds. Follow next_offset even on empty filtered pages."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *backlogArgs) (*mcpsdk.CallToolResult, any, error) {
		return coveragePage(ctx, dbc, momentArgs{Channel: a.Channel, Offset: a.Offset, PageSize: a.PageSize}, "", a.Min)
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "find_unclipped_moments", Description: "Rank short or long source ranges for one video_id or channel by topic changes, laughs, audio peaks and speaker exchanges when available. Defaults to untouched footage only. Always skips dropped, archived, excluded and claimed ranges. Channel pages scan 20 episodes by default, up to 50."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *momentArgs) (*mcpsdk.CallToolResult, any, error) {
		if a.Format == "" {
			a.Format = "short"
		}
		return coveragePage(ctx, dbc, *a, "", 0)
	})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "search_unclipped_topics", Description: "Find untouched compilation moments matching a topic across a channel. Returns ranked source ranges and excerpts. Follow next_offset for older episodes. Scans 20 episodes per page by default, up to 50."}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *topicArgs) (*mcpsdk.CallToolResult, any, error) {
		topic := strings.TrimSpace(a.Topic)
		if topic == "" {
			return nil, nil, errors.New("topic required")
		}
		return coveragePage(ctx, dbc, momentArgs{Channel: a.Channel, Format: "short", Offset: a.Offset, PageSize: a.PageSize, Limit: a.Limit}, topic, 0)
	})
}

func coveragePage(ctx context.Context, dbc *db.DatabaseConnection, a momentArgs, topic string, minimum float64) (*mcpsdk.CallToolResult, any, error) {
	tok := tokenFrom(ctx)
	if tok == nil {
		return nil, nil, errors.New("authentication required")
	}
	if (strings.TrimSpace(a.VideoID) == "") == (strings.TrimSpace(a.Channel) == "") {
		return nil, nil, errors.New("provide exactly one video_id or channel")
	}
	if a.PageSize == 0 {
		a.PageSize = 20
	}
	if a.Limit == 0 {
		a.Limit = 20
	}
	if a.Format != "" && a.Format != "short" && a.Format != "long" {
		return nil, nil, errors.New("format must be short or long")
	}
	if a.PageSize < 1 || a.PageSize > 50 || a.Offset < 0 || a.Offset > 1<<30 || a.Limit < 1 || a.Limit > 100 || minimum < 0 || minimum > 100 {
		return nil, nil, errors.New("expected page_size 1–50, offset >= 0, limit 1–100 and min_uncovered_pct 0–100")
	}
	workspace, _, err := workspaceTenant(ctx)
	if err != nil {
		return nil, nil, err
	}
	q := dbc.Queries(ctx)
	params := db.CoverageEpisodesParams{Workspace: workspace, PageOffset: int32(a.Offset), PageSize: int32(a.PageSize + 1), Topic: topic}
	if a.VideoID != "" {
		id, err := parseUUID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		if err := requireWorkspaceVideo(ctx, q, id); err != nil {
			return nil, nil, err
		}
		params.Episode = id
		params.PageOffset = 0
		params.PageSize = 1
	} else {
		resolved, matches, _, err := resolveChannelForList(ctx, q, a.Channel)
		if err != nil {
			return nil, nil, err
		}
		if len(matches) > 0 {
			return jsonResult(map[string]any{"matches": matches})
		}
		if resolved.Row != nil {
			params.ChannelUUID = resolved.Row.ID
		} else {
			params.ChannelName = resolved.Overview.Uploader
		}
	}
	episodes, err := clipcoverage.Load(ctx, q, tok.UserID, params, a.Format != "")
	if err != nil {
		return nil, nil, err
	}
	if params.Episode.Valid {
		if len(episodes) == 0 {
			return nil, nil, errors.New("video not found")
		}
		if a.Format == "" {
			return jsonResult(episodes[0])
		}
	}
	result := map[string]any{}
	if len(episodes) > a.PageSize {
		result["next_offset"] = a.Offset + a.PageSize
		episodes = episodes[:a.PageSize]
	}
	result["episodes_scanned"] = len(episodes)
	if a.Format == "" {
		backlog := make([]*clipcoverage.Episode, 0, len(episodes))
		for _, e := range episodes {
			if len(e.Uncovered) > 0 && e.UncoveredPct >= minimum {
				backlog = append(backlog, e)
			}
		}
		result["episodes"] = backlog
	} else {
		search := clipcoverage.Search{Format: a.Format, Topic: topic, IncludeCovered: a.ExcludeCovered != nil && !*a.ExcludeCovered, IncludeAds: a.ExcludeAds != nil && !*a.ExcludeAds}
		var candidates []clipcoverage.Moment
		for _, e := range episodes {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			peaks, bucket, _ := loadWaveform(e.VideoID)
			candidates = append(candidates, e.Moments(search, peaks, bucket)...)
		}
		result["moments"] = clipcoverage.Rank(candidates, a.Limit)
	}
	return jsonResult(result)
}
