package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	golanguage "golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/youtube"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/utils/language"
)

const youtubeDataAPILimits = " Comment pinning and end screens are not available in the YouTube Data API."

type updateYouTubeVideoArgs struct {
	AccountID   string    `json:"account_id"`
	VideoID     string    `json:"video_id" jsonschema:"YouTube video id owned by the connected account"`
	Title       *string   `json:"title,omitempty" jsonschema:"Optional title, at most 100 characters. Omitted keeps the current title."`
	Description *string   `json:"description,omitempty" jsonschema:"Optional description, at most 5000 characters. Omitted keeps the current description."`
	Tags        *[]string `json:"tags,omitempty" jsonschema:"Optional tags. Omitted keeps the current tags."`
	CategoryID  *string   `json:"category_id,omitempty" jsonschema:"Optional YouTube category id. Omitted keeps the current category."`
}

type setYouTubeThumbnailArgs struct {
	AccountID     string `json:"account_id"`
	VideoID       string `json:"video_id" jsonschema:"YouTube video id owned by the connected account"`
	ProjectID     string `json:"project_id,omitempty" jsonschema:"Stitch project that owns thumbnail_id"`
	ThumbnailID   string `json:"thumbnail_id,omitempty" jsonschema:"Rendered Rewind thumbnail on project_id"`
	ThumbnailPath string `json:"thumbnail_path,omitempty" jsonschema:"JPEG or PNG cover, at most 2 MiB"`
}

type uploadYouTubeCaptionsArgs struct {
	AccountID     string `json:"account_id"`
	VideoID       string `json:"video_id" jsonschema:"YouTube video id owned by the connected account"`
	RewindVideoID string `json:"rewind_video_id" jsonschema:"Rewind video whose stored transcript is uploaded"`
	Language      string `json:"language,omitempty" jsonschema:"BCP-47 language. Omitted uses the stored transcript language."`
	Format        string `json:"format,omitempty" jsonschema:"srt or vtt. Defaults to srt."`
	Name          string `json:"name,omitempty" jsonschema:"Caption track name. Defaults to Rewind."`
}

type postYouTubeCommentArgs struct {
	AccountID string `json:"account_id"`
	VideoID   string `json:"video_id"`
	Text      string `json:"text"`
}

type listYouTubeCommentsArgs struct {
	AccountID string `json:"account_id"`
	VideoID   string `json:"video_id"`
	Limit     int    `json:"limit,omitempty" jsonschema:"1 to 100. Defaults to 20."`
}

type replyYouTubeCommentArgs struct {
	AccountID string `json:"account_id"`
	ParentID  string `json:"parent_id" jsonschema:"YouTube comment id to reply to"`
	Text      string `json:"text"`
}

func registerYouTubeMetadataTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "update_youtube_video", Description: "Administrator only: update a live YouTube video's title, description, tags, or category. The current snippet is read first and omitted fields stay. Requires mcp:write." + youtubeDataAPILimits}, updateYouTubeVideoMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "set_youtube_thumbnail", Description: "Administrator only: set the cover on a YouTube video the connected account already owns. Does not upload the video again. Pass thumbnail_id with project_id, or thumbnail_path for a JPEG or PNG no larger than 2 MiB under the exports directory. A selected thumbnail uses the variant asset pin. Requires mcp:write."}, setYouTubeThumbnailMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "upload_youtube_captions", Description: "Administrator only: upload a Rewind transcript to a YouTube video the connected account owns. Format is srt or vtt. An existing track for the same language is replaced. Requires mcp:write." + youtubeDataAPILimits}, uploadYouTubeCaptionsMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "post_youtube_comment", Description: "Administrator only: post a top-level comment on a YouTube video the connected account owns. Requires mcp:write." + youtubeDataAPILimits}, postYouTubeCommentMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_youtube_comments", Description: "Administrator only: list recent comments on a YouTube video the connected account owns. Read-only." + youtubeDataAPILimits}, listYouTubeCommentsMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "reply_youtube_comment", Description: "Administrator only: reply to a comment on a YouTube video the connected account owns. Requires mcp:write." + youtubeDataAPILimits}, replyYouTubeCommentMCP(dbc))
}

func updateYouTubeVideoMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *updateYouTubeVideoArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *updateYouTubeVideoArgs) (*mcpsdk.CallToolResult, any, error) {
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
		snippet, err := (youtube.Client{}).UpdateVideoSnippet(ctx, account, in.VideoID, youtube.VideoSnippetUpdate{
			Title: in.Title, Description: in.Description, Tags: in.Tags, CategoryID: in.CategoryID,
		})
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(snippet)
	}
}

func setYouTubeThumbnailMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *setYouTubeThumbnailArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *setYouTubeThumbnailArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := youtubeManagementAdmin(ctx, dbc, true); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("account_id and video_id are required")
		}
		token := tokenFrom(ctx)
		path, err := resolveCallerThumbnail(ctx, dbc, token.UserID, in.ProjectID, in.ThumbnailID, in.ThumbnailPath)
		if err != nil {
			return nil, nil, err
		}
		account, err := selectedYouTubeAccount(ctx, dbc, in.AccountID)
		if err != nil {
			return nil, nil, err
		}
		if err := (youtube.Client{}).UpdateThumbnail(ctx, account, strings.TrimSpace(in.VideoID), path); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"updated": true, "video_id": strings.TrimSpace(in.VideoID), "thumbnail_status": "applied"})
	}
}

func uploadYouTubeCaptionsMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *uploadYouTubeCaptionsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *uploadYouTubeCaptionsArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := youtubeManagementAdmin(ctx, dbc, true); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" || strings.TrimSpace(in.RewindVideoID) == "" {
			return nil, nil, fmt.Errorf("account_id, video_id, and rewind_video_id are required")
		}
		body, trackLang, err := rewindCaptionBody(ctx, dbc, in.RewindVideoID, in.Language, in.Format)
		if err != nil {
			return nil, nil, err
		}
		account, err := selectedYouTubeAccount(ctx, dbc, in.AccountID)
		if err != nil {
			return nil, nil, err
		}
		track, err := (youtube.Client{}).UploadCaptions(ctx, account, in.VideoID, trackLang, in.Name, body)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(track)
	}
}

func postYouTubeCommentMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *postYouTubeCommentArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *postYouTubeCommentArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := youtubeManagementAdmin(ctx, dbc, true); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("account_id, video_id, and text are required")
		}
		account, err := selectedYouTubeAccount(ctx, dbc, in.AccountID)
		if err != nil {
			return nil, nil, err
		}
		comment, err := (youtube.Client{}).PostComment(ctx, account, in.VideoID, in.Text)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(comment)
	}
}

func listYouTubeCommentsMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listYouTubeCommentsArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *listYouTubeCommentsArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := youtubeManagementAdmin(ctx, dbc, false); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.VideoID) == "" {
			return nil, nil, fmt.Errorf("account_id and video_id are required")
		}
		account, err := selectedYouTubeAccount(ctx, dbc, in.AccountID)
		if err != nil {
			return nil, nil, err
		}
		comments, err := (youtube.Client{}).ListComments(ctx, account, in.VideoID, in.Limit)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"video_id": strings.TrimSpace(in.VideoID), "comments": comments})
	}
}

func replyYouTubeCommentMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *replyYouTubeCommentArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *replyYouTubeCommentArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := youtubeManagementAdmin(ctx, dbc, true); err != nil {
			return nil, nil, err
		}
		if in == nil || strings.TrimSpace(in.ParentID) == "" {
			return nil, nil, fmt.Errorf("account_id, parent_id, and text are required")
		}
		account, err := selectedYouTubeAccount(ctx, dbc, in.AccountID)
		if err != nil {
			return nil, nil, err
		}
		comment, err := (youtube.Client{}).ReplyToComment(ctx, account, in.ParentID, in.Text)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(comment)
	}
}

func resolveCallerThumbnail(ctx context.Context, dbc *db.DatabaseConnection, caller pgtype.UUID, projectID, thumbnailID, thumbnailPath string) (string, error) {
	if id := strings.TrimSpace(thumbnailID); id != "" {
		project, err := parseUUID(projectID)
		if err != nil {
			return "", fmt.Errorf("project_id is required with thumbnail_id")
		}
		asset, err := parseUUID(id)
		if err != nil {
			return "", fmt.Errorf("invalid thumbnail_id")
		}
		return stitchThumbnailAssetPath(ctx, dbc, caller, project, asset)
	}
	if path := strings.TrimSpace(thumbnailPath); path != "" {
		return path, nil
	}
	return "", fmt.Errorf("thumbnail_id or thumbnail_path is required")
}

func rewindCaptionBody(ctx context.Context, dbc *db.DatabaseConnection, rewindVideoID, lang, format string) ([]byte, string, error) {
	id, err := parseUUID(rewindVideoID)
	if err != nil {
		return nil, "", fmt.Errorf("invalid rewind_video_id")
	}
	q := dbc.Queries(ctx)
	var row *db.VideoTranscript
	trackLang := "en"
	if strings.TrimSpace(lang) == "" {
		row, err = q.GetVideoTranscript(ctx, id)
	} else {
		parsed, parseErr := golanguage.Parse(lang)
		if parseErr != nil {
			return nil, "", fmt.Errorf("language must be a BCP-47 tag")
		}
		trackLang = parsed.String()
		row, err = q.GetVideoTranscriptByLanguage(ctx, &db.GetVideoTranscriptByLanguageParams{VideoID: id, Lang: language.Tag(parsed)})
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", fmt.Errorf("stored transcript was not found")
		}
		return nil, "", err
	}
	if row == nil {
		return nil, "", fmt.Errorf("stored transcript was not found")
	}
	if strings.TrimSpace(lang) == "" && golanguage.Tag(row.Lang) != golanguage.Und {
		trackLang = golanguage.Tag(row.Lang).String()
	}
	cues, err := captions.CuesFromStoredTranscript(row.Cues, row.Raw)
	if err != nil {
		return nil, "", err
	}
	body, err := youtube.CaptionFile(cues, format)
	if err != nil {
		return nil, "", err
	}
	return body, trackLang, nil
}
