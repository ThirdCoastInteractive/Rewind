package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/toolerr"
	"thirdcoast.systems/rewind/internal/youtube"
)

const youtubeManagementDescription = "Administrator only: manage videos and playlists using a connected YouTube account. Account IDs refer to Rewind's shared credential store. Requires mcp:write for changes."

type youtubeAccountArgs struct {
	AccountID string `json:"account_id" jsonschema:"Connected YouTube account UUID from youtube_credential_status"`
}

type updateYouTubeVisibilityArgs struct {
	AccountID        string `json:"account_id"`
	YouTubeChannelID string `json:"youtube_channel_id" jsonschema:"The channel ID reported by YouTube for the selected account"`
	VideoID          string `json:"video_id"`
	Privacy          string `json:"privacy" jsonschema:"private, unlisted, public, or scheduled; scheduling requires private status"`
	PublishAt        string `json:"publish_at,omitempty" jsonschema:"Optional future RFC3339 timestamp; scheduling requires private status"`
	AdminOverride    bool   `json:"admin_override,omitempty" jsonschema:"Change a locked calendar item. The unlock is logged."`
}

type addYouTubePlaylistArgs struct {
	AccountID  string `json:"account_id"`
	PlaylistID string `json:"playlist_id"`
	VideoID    string `json:"video_id"`
}

type createYouTubePlaylistArgs struct {
	AccountID   string `json:"account_id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Privacy     string `json:"privacy,omitempty" jsonschema:"private (default), unlisted, or public"`
}

type deleteYouTubeVideoArgs struct {
	AccountID string `json:"account_id"`
	VideoID   string `json:"video_id"`
}

type youtubeAnalyticsArgs struct {
	AccountID string   `json:"account_id"`
	StartDate string   `json:"start_date"`
	EndDate   string   `json:"end_date"`
	Metrics   []string `json:"metrics" jsonschema:"Supported non-monetary metrics: views, engagedViews, estimatedMinutesWatched, averageViewDuration, averageViewPercentage, likes, comments, shares, subscribersGained, subscribersLost, videosAddedToPlaylists, videosRemovedFromPlaylists"`
	Dimension string   `json:"dimension,omitempty" jsonschema:"Optional day dimension; daily queries are capped at a complete 200-day range"`
	Limit     int      `json:"limit,omitempty" jsonschema:"Optional result row limit, 1..200; default 200 for daily reports"`
}

func registerYouTubeManagementTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "update_youtube_video_visibility", Description: "Change a YouTube video's visibility to private, unlisted, public, or scheduled. Requires mcp:write and either administrator access or access to the Rewind upload record. The selected account must own the target channel and video. Scheduling requires a private, never-before-published video. A locked calendar item returns LOCKED unless admin_override is true, which logs calendar.item_unlocked. publish_at stays in sync on the calendar item."}, updateYouTubeVideoVisibilityMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_youtube_playlists", Description: youtubeManagementDescription + " Returns playlists owned by the selected account. Requires mcp:read."}, listYouTubePlaylistsMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "add_youtube_video_to_playlist", Description: youtubeManagementDescription + " The playlist must belong to the selected account; existing membership is returned without duplication. Requires mcp:write."}, addYouTubeVideoToPlaylistMCP(dbc))
	nonIdempotent := false
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "create_youtube_playlist", Description: youtubeManagementDescription + " Creates a playlist on YouTube. Title is required; privacy defaults to private. Playlist creation is not idempotent; if the outcome is ambiguous, verify the playlist list before retrying. Requires mcp:write.", Annotations: &mcpsdk.ToolAnnotations{IdempotentHint: nonIdempotent}}, createYouTubePlaylistMCP(dbc))
	destructive := true
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_youtube_video", Description: "Administrator only: permanently deletes a YouTube video from the selected connected account. This is irreversible and affects YouTube only. The account's authenticated channel and target video ownership are checked first. Rewind archive files and records are not deleted. Requires mcp:write.", Annotations: &mcpsdk.ToolAnnotations{DestructiveHint: &destructive, IdempotentHint: false}}, deleteYouTubeVideoMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_youtube_analytics", Description: "Administrator only: read private analytics for the selected authenticated account's own YouTube channel (channel==MINE). Date range is required and limited to 366 days; daily reports are limited to 200 days. Supported non-monetary metrics only. If access is denied, reconnect the account and grant YouTube Analytics read access. Requires mcp:read."}, getYouTubeAnalyticsMCP(dbc))
	registerYouTubeMetadataTools(srv, dbc)
	registerYouTubeReadbackTools(srv, dbc)
}

func createYouTubePlaylistMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *createYouTubePlaylistArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *createYouTubePlaylistArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := youtubeManagementAdmin(ctx, dbc, true); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, fmt.Errorf("account_id and title are required")
		}
		if strings.TrimSpace(in.Title) == "" || len([]rune(strings.TrimSpace(in.Title))) > 150 {
			return nil, nil, fmt.Errorf("title is required and must be at most 150 characters")
		}
		if len([]rune(in.Description)) > 5000 {
			return nil, nil, fmt.Errorf("description must be at most 5000 characters")
		}
		if privacy := strings.TrimSpace(in.Privacy); privacy != "" && privacy != "private" && privacy != "unlisted" && privacy != "public" {
			return nil, nil, fmt.Errorf("privacy must be private, unlisted, or public")
		}
		account, err := selectedYouTubeAccount(ctx, dbc, in.AccountID)
		if err != nil {
			return nil, nil, err
		}
		playlist, err := (youtube.Client{}).CreatePlaylist(ctx, account, in.Title, in.Description, in.Privacy)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(playlist)
	}
}

func deleteYouTubeVideoMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *deleteYouTubeVideoArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *deleteYouTubeVideoArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := youtubeManagementAdmin(ctx, dbc, true); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("account_id and video_id are required")
		}
		account, err := selectedYouTubeAccount(ctx, dbc, in.AccountID)
		if err != nil {
			return nil, nil, err
		}
		if err := (youtube.Client{}).DeleteVideo(ctx, account, in.VideoID); err != nil {
			return nil, nil, err
		}
		trackingErr := youtube.UpdateTrackedVideoDeleted(ctx, dbc.Queries(ctx), in.VideoID)
		result := map[string]any{"deleted": true, "video_id": strings.TrimSpace(in.VideoID), "scope": "youtube", "local_tracking_synced": trackingErr == nil}
		if trackingErr != nil {
			result["warning"] = trackingErr.Error()
		}
		return jsonResult(result)
	}
}

func youtubeManagementAdmin(ctx context.Context, dbc *db.DatabaseConnection, write bool) error {
	token := tokenFrom(ctx)
	if token == nil {
		return fmt.Errorf("authentication required")
	}
	if write {
		if err := requireWrite(ctx); err != nil {
			return err
		}
	} else if err := requireMCPRead(ctx); err != nil {
		return err
	}
	if dbc == nil {
		return fmt.Errorf("database is required")
	}
	return runtimecfg.RequireAdmin(ctx, dbc, token.UserID)
}

func selectedYouTubeAccount(ctx context.Context, dbc *db.DatabaseConnection, rawID string) (youtube.Account, error) {
	id, err := uuid.Parse(strings.TrimSpace(rawID))
	if err != nil {
		return youtube.Account{}, fmt.Errorf("account_id must be a YouTube account UUID")
	}
	row, err := dbc.Queries(ctx).GetYouTubeAccountSecrets(ctx, pgtype.UUID{Bytes: id, Valid: true})
	if err != nil || row == nil || !row.Active {
		return youtube.Account{}, fmt.Errorf("active YouTube account not found")
	}
	return youtube.Account{ClientID: row.ClientID, ClientSecret: row.ClientSecret, RefreshToken: row.RefreshToken}, nil
}

func updateYouTubeVideoVisibilityMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *updateYouTubeVisibilityArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *updateYouTubeVisibilityArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := authorizeYouTubeVideoVisibility(ctx, dbc, in); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.YouTubeChannelID) == "" || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("account_id, youtube_channel_id, and video_id are required")
		}
		account, err := selectedYouTubeAccount(ctx, dbc, in.AccountID)
		if err != nil {
			return nil, nil, err
		}
		privacy, publishAt, err := youtube.NormalizePrivacy(in.Privacy, in.PublishAt, time.Now().UTC())
		if err != nil {
			return nil, nil, err
		}
		if blocked, blockErr := refuseLockedYouTubeVisibility(ctx, dbc, in.VideoID, in.AdminOverride); blocked != nil || blockErr != nil {
			return blocked, nil, blockErr
		}
		if err := (youtube.Client{}).UpdateVideoVisibility(ctx, account, in.YouTubeChannelID, in.VideoID, privacy, publishAt); err != nil {
			return nil, nil, err
		}
		if err := youtube.UpdateTrackedVideoVisibility(ctx, dbc.Queries(ctx), in.VideoID, privacy, publishAt); err != nil {
			return nil, nil, err
		}
		if err := syncYouTubeVisibilityCalendar(ctx, dbc, in.VideoID, privacy, publishAt, in.AdminOverride); err != nil {
			return codedErrorResult(err)
		}
		return jsonResult(map[string]any{"updated": true, "video_id": in.VideoID, "youtube_channel_id": in.YouTubeChannelID, "privacy": privacy, "publish_at": publishAt})
	}
}

func refuseLockedYouTubeVisibility(ctx context.Context, dbc *db.DatabaseConnection, videoID string, adminOverride bool) (*mcpsdk.CallToolResult, error) {
	if !stitchDBReady(dbc) {
		return nil, nil
	}
	_, _, items, err := loadCalendarItems(ctx, dbc)
	if err != nil {
		return nil, err
	}
	item, ok := itemForYouTube(items, videoID)
	if !ok || !calendarItemLocked(item) || adminOverride {
		return nil, nil
	}
	te := toolerr.New("LOCKED", "calendar item is locked")
	te.Current = item
	blocked, _, blockErr := codedErrorResult(te)
	return blocked, blockErr
}

func syncYouTubeVisibilityCalendar(ctx context.Context, dbc *db.DatabaseConnection, videoID, privacy, publishAt string, adminOverride bool) error {
	if !stitchDBReady(dbc) {
		return nil
	}
	svc, channelID, items, err := loadCalendarItems(ctx, dbc)
	if err != nil {
		return err
	}
	item, ok := itemForYouTube(items, videoID)
	if !ok {
		return nil
	}
	if adminOverride && calendarItemLocked(item) {
		if itemID := firstString(item, "id", "ID"); itemID != "" {
			if _, err = svc.SetItemLock(ctx, calendarActor(ctx, dbc, ""), itemID, false, "admin_override", nil); err != nil {
				return err
			}
		}
	}
	projectID := firstString(item, "project_id", "ProjectID")
	if projectID == "" {
		return nil
	}
	status := "scheduled"
	if strings.EqualFold(strings.TrimSpace(privacy), "public") {
		status = "published"
	}
	return svc.RecordPublishAttempt(ctx, channelID, projectID, strings.TrimSpace(videoID), status, publishAt, false, true)
}

func authorizeYouTubeVideoVisibility(ctx context.Context, dbc *db.DatabaseConnection, in *updateYouTubeVisibilityArgs) error {
	token := tokenFrom(ctx)
	if token == nil {
		return fmt.Errorf("authentication required")
	}
	if err := requireWrite(ctx); err != nil {
		return err
	}
	if dbc == nil {
		return fmt.Errorf("database is required")
	}
	if youtubeVisibilityAllowed(runtimecfg.RequireAdmin(ctx, dbc, token.UserID) == nil, false) {
		return nil
	}
	if in == nil || strings.TrimSpace(in.VideoID) == "" {
		return fmt.Errorf("video_id is required")
	}
	var ownsVideo bool
	err := func() error {
		v, err := sqlcQueries(dbc.Pool).YoutubeManagementAuthorizeYouTubeVideoVisibilityArgs(ctx, in.VideoID, token.UserID)
		if err != nil {
			return err
		}
		if err = sqlcAssign(&ownsVideo, v); err != nil {
			return err
		}
		return nil
	}()
	if err != nil {
		return err
	}
	if !youtubeVisibilityAllowed(false, ownsVideo) {
		return fmt.Errorf("forbidden: YouTube visibility changes require an admin or access to the uploaded video")
	}
	return nil
}

func youtubeVisibilityAllowed(isAdmin, ownsVideo bool) bool { return isAdmin || ownsVideo }

func listYouTubePlaylistsMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *youtubeAccountArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *youtubeAccountArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := youtubeManagementAdmin(ctx, dbc, false); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, fmt.Errorf("account_id is required")
		}
		account, err := selectedYouTubeAccount(ctx, dbc, in.AccountID)
		if err != nil {
			return nil, nil, err
		}
		playlists, err := (youtube.Client{}).ListPlaylists(ctx, account)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"playlists": playlists})
	}
}

func addYouTubeVideoToPlaylistMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *addYouTubePlaylistArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *addYouTubePlaylistArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := youtubeManagementAdmin(ctx, dbc, true); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, fmt.Errorf("account_id, playlist_id, and video_id are required")
		}
		account, err := selectedYouTubeAccount(ctx, dbc, in.AccountID)
		if err != nil {
			return nil, nil, err
		}
		membership, err := (youtube.Client{}).AddVideoToPlaylist(ctx, account, in.PlaylistID, in.VideoID)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(membership)
	}
}

func getYouTubeAnalyticsMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *youtubeAnalyticsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *youtubeAnalyticsArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := youtubeManagementAdmin(ctx, dbc, false); err != nil {
			return nil, nil, err
		}
		if in == nil {
			return nil, nil, fmt.Errorf("account_id, start_date, end_date, and metrics are required")
		}
		account, err := selectedYouTubeAccount(ctx, dbc, in.AccountID)
		if err != nil {
			return nil, nil, err
		}
		report, err := (youtube.Client{}).Analytics(ctx, account, youtube.AnalyticsQuery{
			StartDate: in.StartDate, EndDate: in.EndDate, Metrics: in.Metrics, Dimension: in.Dimension, Limit: in.Limit,
		})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(report)
	}
}
