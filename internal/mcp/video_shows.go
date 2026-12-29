package mcp

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/videoshows"
)

func registerVideoShowTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	write := " Requires mcp:write and an accessible video in the active workspace, when scoped."
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "link_video_show", Description: "Link a video to an explicit show, with optional episode metadata and source/confidence. dry_run validates and previews without writing." + write}, linkVideoShow(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "unlink_video_show", Description: "Remove one explicit video/show link. dry_run validates and previews without writing." + write}, unlinkVideoShow(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_show_videos", Description: "List videos explicitly linked to a show plus channel-fallback videos when include_channel is true. Each row identifies manual, auto, or channel linkage. Results are workspace-scoped when the token has a workspace."}, listShowVideos(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "link_show_videos_by_title", Description: "Preview or link unassigned videos from one workspace channel whose titles match a Go regular expression. Existing explicit show links and their metadata are preserved. A channel fallback alone is eligible. Matches identify new links, existing target links, and videos assigned elsewhere. The first capture group in episode_regex, or otherwise title_regex, supplies a positive episode number for a new link. dry_run writes nothing." + write}, linkShowVideosByTitle(dbc))
}

type linkVideoShowArgs struct {
	VideoID       string   `json:"video_id" jsonschema:"Workspace video UUID"`
	ShowCreatorID string   `json:"show_creator_id" jsonschema:"Show creator UUID"`
	EpisodeNumber *int32   `json:"episode_number,omitempty"`
	EpisodeDate   string   `json:"episode_date,omitempty" jsonschema:"Air date YYYY-MM-DD"`
	Source        string   `json:"source,omitempty" jsonschema:"manual (default) or auto"`
	Confidence    *float32 `json:"confidence,omitempty" jsonschema:"Auto-match confidence from 0 to 1"`
	DryRun        bool     `json:"dry_run,omitempty"`
}

type unlinkVideoShowArgs struct {
	VideoID       string `json:"video_id"`
	ShowCreatorID string `json:"show_creator_id"`
	DryRun        bool   `json:"dry_run,omitempty"`
}
type listShowVideosArgs struct {
	ShowCreatorID  string `json:"show_creator_id"`
	IncludeChannel *bool  `json:"include_channel,omitempty"`
	Page           int32  `json:"page,omitempty"`
	Limit          int32  `json:"limit,omitempty"`
}
type bulkShowVideosArgs struct {
	ShowCreatorID string   `json:"show_creator_id"`
	ChannelID     string   `json:"channel_id"`
	TitleRegex    string   `json:"title_regex"`
	EpisodeRegex  string   `json:"episode_regex,omitempty"`
	DryRun        bool     `json:"dry_run,omitempty"`
	Source        string   `json:"source,omitempty"`
	Confidence    *float32 `json:"confidence,omitempty"`
}

func linkVideoShow(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *linkVideoShowArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *linkVideoShowArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("video_id and show_creator_id are required")
		}
		video, err := parseUUID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		show, err := parseUUID(a.ShowCreatorID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireWorkspaceVideo(ctx, dbc.Queries(ctx), video); err != nil {
			return nil, nil, err
		}
		videoRow, err := dbc.Queries(ctx).GetVideoByID(ctx, video)
		if err != nil || !videoRow.TenantID.Valid {
			return nil, nil, fmt.Errorf("video not found")
		}
		tenant := videoRow.TenantID
		var date *time.Time
		if strings.TrimSpace(a.EpisodeDate) != "" {
			parsed, e := time.Parse("2006-01-02", strings.TrimSpace(a.EpisodeDate))
			if e != nil {
				return nil, nil, fmt.Errorf("episode_date must be YYYY-MM-DD")
			}
			date = &parsed
		}
		actor := ""
		if tok := tokenFrom(ctx); tok != nil {
			actor = tok.UserID.String()
		}
		result, err := videoshows.New(dbc.Pool).Link(ctx, videoshows.LinkInput{VideoID: video, ShowCreatorID: show, TenantID: tenant, Source: a.Source, Confidence: a.Confidence, EpisodeNumber: a.EpisodeNumber, EpisodeDate: date, CreatedBy: actor}, a.DryRun)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(result)
	}
}

func unlinkVideoShow(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *unlinkVideoShowArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *unlinkVideoShowArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil {
			return nil, nil, fmt.Errorf("video_id and show_creator_id are required")
		}
		video, err := parseUUID(a.VideoID)
		if err != nil {
			return nil, nil, err
		}
		show, err := parseUUID(a.ShowCreatorID)
		if err != nil {
			return nil, nil, err
		}
		if err = requireWorkspaceVideo(ctx, dbc.Queries(ctx), video); err != nil {
			return nil, nil, err
		}
		videoRow, err := dbc.Queries(ctx).GetVideoByID(ctx, video)
		if err != nil || !videoRow.TenantID.Valid {
			return nil, nil, fmt.Errorf("video not found")
		}
		tenant := videoRow.TenantID
		result, err := videoshows.New(dbc.Pool).Unlink(ctx, video, show, tenant, a.DryRun)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(result)
	}
}

func listShowVideos(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listShowVideosArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *listShowVideosArgs) (*mcpsdk.CallToolResult, any, error) {
		if a == nil {
			return nil, nil, fmt.Errorf("show_creator_id is required")
		}
		show, err := parseUUID(a.ShowCreatorID)
		if err != nil {
			return nil, nil, err
		}
		tenant, scoped, err := workspaceTenant(ctx)
		if err != nil {
			return nil, nil, err
		}
		creator, err := dbc.Queries(ctx).GetCreator(ctx, show)
		if err != nil || creator.ArchivedAt.Valid {
			return nil, nil, fmt.Errorf("show not found")
		}
		limit := a.Limit
		if limit <= 0 || limit > 100 {
			limit = 50
		}
		page := a.Page
		if page < 1 {
			page = 1
		}
		if page > 1_000_000 {
			return nil, nil, fmt.Errorf("page is too large")
		}
		include := a.IncludeChannel == nil || *a.IncludeChannel
		var tenantArg pgtype.UUID
		if scoped {
			tenantArg = tenant
		}
		params := &db.CountShowVideosParams{ShowCreatorID: show, IncludeChannel: include, TenantID: tenantArg}
		total, err := dbc.Queries(ctx).CountShowVideos(ctx, params)
		if err != nil {
			return nil, nil, err
		}
		rows, err := dbc.Queries(ctx).ListShowVideos(ctx, &db.ListShowVideosParams{ShowCreatorID: show, IncludeChannel: include, TenantID: tenantArg, PageLimit: limit, PageOffset: (page - 1) * limit})
		if err != nil {
			return nil, nil, err
		}
		out := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			channelName := r.Uploader
			if r.ChannelName != nil {
				channelName = *r.ChannelName
			}
			entry := map[string]any{"id": uuidString(r.ID), "title": r.Title, "uploader": r.Uploader, "channel": channelName, "link": r.Link, "source": r.Source}
			if r.EpisodeNumber != nil {
				entry["episode_number"] = *r.EpisodeNumber
			}
			if r.EpisodeDate.Valid {
				entry["episode_date"] = r.EpisodeDate.Time.Format("2006-01-02")
			}
			if r.DurationSeconds != nil {
				entry["duration_seconds"] = *r.DurationSeconds
			}
			out = append(out, entry)
		}
		return jsonResult(map[string]any{"show_creator_id": uuidString(show), "page": page, "limit": limit, "total": total, "videos": out})
	}
}

func linkShowVideosByTitle(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *bulkShowVideosArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *bulkShowVideosArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if a == nil || strings.TrimSpace(a.TitleRegex) == "" {
			return nil, nil, fmt.Errorf("show_creator_id, channel_id, and title_regex are required")
		}
		show, err := parseUUID(a.ShowCreatorID)
		if err != nil {
			return nil, nil, err
		}
		channel, err := parseUUID(a.ChannelID)
		if err != nil {
			return nil, nil, err
		}
		creator, err := dbc.Queries(ctx).GetCreator(ctx, show)
		if err != nil || creator.ArchivedAt.Valid {
			return nil, nil, fmt.Errorf("show not found")
		}
		titleRE, err := regexp.Compile(a.TitleRegex)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid title_regex: %w", err)
		}
		var episodeRE *regexp.Regexp
		if strings.TrimSpace(a.EpisodeRegex) != "" {
			episodeRE, err = regexp.Compile(a.EpisodeRegex)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid episode_regex: %w", err)
			}
			if episodeRE.NumSubexp() == 0 {
				return nil, nil, fmt.Errorf("episode_regex must provide a capture group")
			}
		}
		if err := validateShowLinkOptions(a.Source, a.Confidence); err != nil {
			return nil, nil, err
		}
		if _, err = dbc.Queries(ctx).GetChannel(ctx, channel); err != nil {
			return nil, nil, fmt.Errorf("channel not found")
		}
		tenant, scoped, err := workspaceTenant(ctx)
		if err != nil {
			return nil, nil, err
		}
		rows, err := dbc.Queries(ctx).ListChannelVideosForShowLink(ctx, &db.ListChannelVideosForShowLinkParams{ChannelID: channel, TenantID: tenant, RowLimit: 10001})
		if err != nil {
			return nil, nil, err
		}
		if len(rows) > 10000 {
			return nil, nil, fmt.Errorf("channel has more than 10000 videos; narrow the channel scope")
		}
		if !scoped && len(rows) > 0 {
			tenant = rows[0].TenantID
			for _, row := range rows[1:] {
				if row.TenantID != tenant {
					return nil, nil, fmt.Errorf("channel spans multiple workspaces; specify a workspace")
				}
			}
		}
		inputs := make([]videoshows.LinkInput, 0)
		matches := make([]map[string]any, 0)
		actor := ""
		if tok := tokenFrom(ctx); tok != nil {
			actor = tok.UserID.String()
		}
		for _, row := range rows {
			if !titleRE.MatchString(row.Title) {
				continue
			}
			episodePattern := titleRE
			if episodeRE != nil {
				episodePattern = episodeRE
			}
			match := episodePattern.FindStringSubmatch(row.Title)
			var number *int32
			if episodeRE != nil && len(match) < 2 {
				return nil, nil, fmt.Errorf("episode_regex did not match a capture for %q", row.Title)
			}
			if len(match) > 1 && strings.TrimSpace(match[1]) != "" {
				n, e := strconv.ParseInt(match[1], 10, 32)
				if e != nil || n <= 0 {
					return nil, nil, fmt.Errorf("episode capture for %q must be a positive integer", row.Title)
				}
				v := int32(n)
				number = &v
			} else if episodeRE != nil {
				return nil, nil, fmt.Errorf("episode_regex capture for %q must be a positive integer", row.Title)
			}
			inputs = append(inputs, videoshows.LinkInput{VideoID: row.ID, ShowCreatorID: show, Source: a.Source, Confidence: a.Confidence, EpisodeNumber: number, CreatedBy: actor})
			entry := map[string]any{"video_id": uuidString(row.ID), "title": row.Title}
			matches = append(matches, entry)
		}
		if len(inputs) == 0 {
			return jsonResult(map[string]any{"dry_run": a.DryRun, "show_creator_id": uuidString(show), "channel_id": uuidString(channel), "match_count": 0, "change_count": 0, "matches": matches, "results": []any{}})
		}
		results, err := videoshows.New(dbc.Pool).LinkTitleMatches(ctx, tenant, inputs, a.DryRun)
		if err != nil {
			return nil, nil, err
		}
		changes := 0
		for i, result := range results {
			matches[i]["action"] = result.Action
			if result.Changed {
				changes++
			}
			if result.EpisodeNumber != nil {
				matches[i]["episode_number"] = *result.EpisodeNumber
			}
		}
		return jsonResult(map[string]any{"dry_run": a.DryRun, "show_creator_id": uuidString(show), "channel_id": uuidString(channel), "match_count": len(matches), "change_count": changes, "matches": matches, "results": results})
	}
}

func validateShowLinkOptions(source string, confidence *float32) error {
	if source != "" && source != "manual" && source != "auto" {
		return fmt.Errorf("source must be manual or auto")
	}
	if confidence != nil && (*confidence < 0 || *confidence > 1) {
		return fmt.Errorf("confidence must be between 0 and 1")
	}
	return nil
}
