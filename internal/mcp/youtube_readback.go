package mcp

import (
	"context"
	"fmt"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/youtube"
)

type youtubeReadbackArgs struct {
	AccountID string `json:"account_id,omitempty" jsonschema:"Connected YouTube account UUID. Required when multiple accounts are active."`
	VideoID   string `json:"video_id" jsonschema:"YouTube video ID, including a private or scheduled upload."`
}

type relatedVideoArgs struct {
	AccountID     string `json:"account_id,omitempty" jsonschema:"Connected YouTube account UUID. Required when multiple accounts are active."`
	ShortID       string `json:"short_id" jsonschema:"YouTube ID of the Short."`
	ParentVideoID string `json:"parent_video_id" jsonschema:"YouTube ID of a public or unlisted video on the same channel."`
}

func readbackAccount(ctx context.Context, dbc *db.DatabaseConnection, id string) (youtube.Account, error) {
	if err := youtubeManagementAdmin(ctx, dbc, false); err != nil {
		return youtube.Account{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		accounts, err := dbc.Queries(ctx).ListYouTubeAccounts(ctx)
		if err != nil {
			return youtube.Account{}, err
		}
		for _, a := range accounts {
			if a == nil || !a.Active || !a.Connected {
				continue
			}
			if id != "" {
				return youtube.Account{}, fmt.Errorf("multiple connected YouTube accounts, select account_id from youtube_credential_status")
			}
			id = a.ID.String()
		}
		if id == "" {
			return youtube.Account{}, fmt.Errorf("no active connected YouTube account")
		}
	}
	return selectedYouTubeAccount(ctx, dbc, id)
}

func registerYouTubeReadbackTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "get_youtube_video_metadata", Description: "Read live owner metadata from YouTube including private and scheduled uploads (administrator, mcp:read). Returns title, description, description chapters, tags, visibility, schedule, upload status and thumbnail status. YouTube does not expose generated chapters.", Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: true}},
		func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *youtubeReadbackArgs) (*mcpsdk.CallToolResult, any, error) {
			if in == nil {
				return nil, nil, fmt.Errorf("video_id is required")
			}
			account, err := readbackAccount(ctx, dbc, in.AccountID)
			if err != nil {
				return nil, nil, err
			}
			data, err := (youtube.Client{}).ReadVideoMetadata(ctx, account, in.VideoID)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(data)
		})
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_related_video", Description: "Prepare a Shorts related-video edit for Studio without applying it (administrator, mcp:read). Verifies both YouTube IDs, channel ownership and parent visibility, then returns a Studio link. YouTube's Data API cannot set this field. This tool always returns applied=false and makes no changes.", Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: true}},
		func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *relatedVideoArgs) (*mcpsdk.CallToolResult, any, error) {
			if in == nil {
				return nil, nil, fmt.Errorf("short_id and parent_video_id are required")
			}
			account, err := readbackAccount(ctx, dbc, in.AccountID)
			if err != nil {
				return nil, nil, err
			}
			data, err := (youtube.Client{}).PrepareRelatedVideo(ctx, account, in.ShortID, in.ParentVideoID)
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(data)
		})
}
