package mcp

import (
	"context"
	"fmt"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/youtube"
)

type listNotUploadedArgs struct {
	Limit  int32 `json:"limit,omitempty"`
	Offset int32 `json:"offset,omitempty"`
}

func registerListNotUploadedTool(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_not_uploaded",
		Description: "List finished clip and Stitch exports visible to you that do not have a confirmed YouTube upload. Includes project-wide blockers from older exports, state, allowed_action, upload_export_id, and upload_updated_at. When allowed_action is publish_export_to_youtube, a person already authorized project recovery: use authorized_export_id (the newest ready export) to consume it once. Results are paged, with a maximum of 100 per call. Use publish_export_to_youtube to upload through Rewind's shared tracking path. Requires mcp:read.",
	}, listNotUploaded(dbc))
}

func listNotUploaded(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listNotUploadedArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *listNotUploadedArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireMCPRead(ctx); err != nil {
			return nil, nil, err
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("database is required")
		}
		token := tokenFrom(ctx)
		if token == nil || !token.UserID.Valid {
			return nil, nil, fmt.Errorf("authentication required")
		}
		limit, offset := int32(50), int32(0)
		if args != nil {
			if args.Limit != 0 {
				limit = args.Limit
			}
			offset = args.Offset
		}
		if limit < 1 || limit > 100 || offset < 0 {
			return nil, nil, fmt.Errorf("limit must be 1..100 and offset must be nonnegative")
		}
		admin := runtimecfg.RequireAdmin(ctx, dbc, token.UserID) == nil
		rows, err := dbc.Queries(ctx).ListNotUploaded(ctx, &db.ListNotUploadedParams{
			UserID: token.UserID, IsAdmin: admin, RowLimit: limit, RowOffset: offset,
		})
		if err != nil {
			return nil, nil, err
		}
		items := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			item := map[string]any{
				"export_kind":   row.ExportKind,
				"export_id":     row.ExportID.String(),
				"title":         row.Title,
				"created_at":    row.CreatedAt.Time,
				"upload_status": row.UploadStatus,
			}
			if row.ProjectID.Valid {
				item["project_id"] = row.ProjectID.String()
			}
			addUploadRecoveryState(item, row, time.Now())
			if row.YoutubeVideoID != nil {
				item["youtube_video_id"] = *row.YoutubeVideoID
			}
			if row.Privacy != nil {
				item["privacy"] = *row.Privacy
			}
			if row.ScheduledPublishAt.Valid {
				item["scheduled_publish_at"] = row.ScheduledPublishAt.Time
			}
			if row.LastError != nil && *row.LastError != "" {
				item["last_error"] = *row.LastError
			}
			items = append(items, item)
		}
		return jsonResult(map[string]any{"items": items, "limit": limit, "offset": offset})
	}
}

func addUploadRecoveryState(item map[string]any, row *db.ListNotUploadedRow, now time.Time) {
	videoID := ""
	if row.YoutubeVideoID != nil {
		videoID = *row.YoutubeVideoID
	}
	state, action, _, blocked := youtube.ClassifyProjectPublish("", []youtube.PublishHold{{
		Status: row.UploadStatus, VideoID: videoID, UpdatedAt: row.UploadUpdatedAt.Time, ReconcileOpen: row.ReconcileOpen,
	}}, now)
	if row.UploadExportID.Valid {
		item["upload_export_id"] = row.UploadExportID.String()
	}
	if row.UploadUpdatedAt.Valid {
		item["upload_updated_at"] = row.UploadUpdatedAt.Time
	}
	if !blocked {
		return
	}
	item["state"], item["allowed_action"], item["retryable"] = state, action, false
	if state == youtube.StateNeedsReconciliation {
		item["upload_status"] = "unknown"
		if row.ProjectID.Valid {
			item["recovery_url"] = "/review/approved"
			if videoID == "" {
				item["allowed_action"] = "authorize_youtube_upload_recovery"
			}
		}
		if row.ReconcileOpen {
			item["authorized_export_id"] = row.RecoveryExportID.String()
			item["allowed_action"] = "publish_export_to_youtube"
		}
	}
}
