package mcp

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/storage"
)

type storageDeleteArgs struct {
	VideoID         string `json:"video_id,omitempty" jsonschema:"Video UUID"`
	ChannelID       string `json:"channel_id,omitempty" jsonschema:"Channel UUID"`
	DeleteGenerated bool   `json:"delete_generated,omitempty" jsonschema:"Also delete generated files such as seek images, preview, waveform, and thumbnails"`
	DeleteMetadata  bool   `json:"delete_metadata,omitempty" jsonschema:"Also delete the library row, clips, and markers"`
	ArchiveProjects bool   `json:"archive_projects,omitempty" jsonschema:"Project archives require a person in Rewind"`
	DryRun          bool   `json:"dry_run,omitempty" jsonschema:"Report impact without changing data"`
	ConfirmToken    string `json:"confirm_token,omitempty" jsonschema:"Must be delete for a non-dry-run request"`
}

type protectStorageArgs struct {
	VideoID   string `json:"video_id,omitempty" jsonschema:"Video UUID"`
	ChannelID string `json:"channel_id,omitempty" jsonschema:"Channel UUID"`
	Protected bool   `json:"protected" jsonschema:"Whether the item should be protected"`
}

type listStorageArgs struct {
	Sort  string `json:"sort,omitempty" jsonschema:"Sort by bytes, last_clipped, or name"`
	Limit int    `json:"limit,omitempty" jsonschema:"Page size, up to 100"`
	Page  int    `json:"page,omitempty" jsonschema:"One-based page number"`
}

func registerStorageTools(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_video", Description: "Delete one video's source file now. delete_generated and delete_metadata default to false. Set dry_run=true to preview without writing. Admin only; requires mcp:write. confirm_token must be delete unless dry_run is true."}, deleteVideoMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "delete_channel", Description: "Delete each video on a channel that still has a source, generated files, or a library row. delete_generated and delete_metadata default to false. The channel row is removed only when no videos remain and delete_metadata is true. Set dry_run=true to preview without writing. Admin only; requires mcp:write. confirm_token must be delete unless dry_run is true."}, deleteChannelMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "protect_video", Description: "Protect or unprotect one archived video from storage deletion. Admin only; requires mcp:write."}, protectVideoMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "protect_channel", Description: "Protect or unprotect one channel and its videos from storage deletion. Admin only; requires mcp:write."}, protectChannelMCP(dbc))
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "list_storage", Description: "List per-channel storage use, clip activity, protection state, and recent cleanup progress or errors. Admin only; requires mcp:write."}, listStorageMCP(dbc))
}

func deleteVideoMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *storageDeleteArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *storageDeleteArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &storageDeleteArgs{}
		}
		if err := requireDeleteConfirm(ctx, args.DryRun, args.ConfirmToken); err != nil {
			return nil, nil, err
		}
		if err := requireStorageAdmin(ctx, dbc); err != nil {
			return nil, nil, err
		}
		id, err := uuid.Parse(args.VideoID)
		if err != nil {
			return nil, nil, fmt.Errorf("valid video_id is required")
		}
		body, err := storageDeleteBody(ctx, dbc, []uuid.UUID{id}, args, "")
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(body)
	}
}

func deleteChannelMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *storageDeleteArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *storageDeleteArgs) (*mcpsdk.CallToolResult, any, error) {
		if args == nil {
			args = &storageDeleteArgs{}
		}
		if err := requireDeleteConfirm(ctx, args.DryRun, args.ConfirmToken); err != nil {
			return nil, nil, err
		}
		if err := requireStorageAdmin(ctx, dbc); err != nil {
			return nil, nil, err
		}
		id, err := uuid.Parse(args.ChannelID)
		if err != nil {
			return nil, nil, fmt.Errorf("valid channel_id is required")
		}
		rows, err := dbc.Queries(ctx).StorageChannelVideoIDs(ctx, pgtype.UUID{Bytes: id, Valid: true})
		if err != nil {
			return nil, nil, err
		}
		ids := make([]uuid.UUID, 0, len(rows))
		for _, row := range rows {
			if row.Valid {
				ids = append(ids, uuid.UUID(row.Bytes))
			}
		}
		body, err := storageDeleteBody(ctx, dbc, ids, args, id.String())
		if err != nil || args.DryRun || !args.DeleteMetadata {
			if err != nil {
				return nil, nil, err
			}
			return jsonResult(body)
		}
		left, err := dbc.Queries(ctx).StorageChannelVideoIDs(ctx, pgtype.UUID{Bytes: id, Valid: true})
		if err != nil {
			return nil, nil, err
		}
		if len(left) == 0 {
			n, err := dbc.Queries(ctx).StorageDeleteEmptyChannel(ctx, pgtype.UUID{Bytes: id, Valid: true})
			if err != nil {
				return nil, nil, err
			}
			if n > 0 {
				body["metadata_deleted"] = true
				body["channel_deleted"] = true
			}
		}
		return jsonResult(body)
	}
}

func storageDeleteBody(ctx context.Context, dbc *db.DatabaseConnection, ids []uuid.UUID, args *storageDeleteArgs, channelID string) (map[string]any, error) {
	if args.ArchiveProjects {
		return nil, fmt.Errorf("a person must resolve project references before removing source media")
	}
	root := storage.MediaRoot()
	if args.DryRun {
		preview, err := storage.PreviewDelete(ctx, dbc, ids, root)
		if err != nil {
			return nil, err
		}
		var source, generated int64
		refusals := []string{}
		for _, item := range preview {
			s, g, _ := storage.ChosenBytes(item, args.DeleteGenerated)
			source += s
			generated += g
			if text := storage.RefusalText(item.Title, item.Refusals); text != "" {
				refusals = append(refusals, text)
			}
		}
		body := map[string]any{
			"dry_run": true, "source_bytes_deleted": source, "generated_bytes_deleted": generated,
			"metadata_deleted": false, "refusals": refusals, "videos": len(preview),
		}
		if channelID != "" {
			body["channel_id"] = channelID
		}
		return body, nil
	}
	token := tokenFrom(ctx)
	actor := ""
	if token != nil {
		actor = token.UserID.String()
	}
	results, err := storage.DeleteNow(ctx, dbc, storage.DeleteOptions{
		IDs: ids, DeleteGenerated: args.DeleteGenerated, DeleteMetadata: args.DeleteMetadata,
		Explicit: true, Actor: actor, Root: root,
	})
	if err != nil {
		return nil, err
	}
	var source, generated int64
	metadata := false
	refusals := []string{}
	for _, result := range results {
		source += result.SourceBytesDeleted
		generated += result.GeneratedBytesDeleted
		metadata = metadata || result.MetadataDeleted
		if result.Refused {
			refusals = append(refusals, result.Status)
		}
	}
	body := map[string]any{
		"dry_run": false, "source_bytes_deleted": source, "generated_bytes_deleted": generated,
		"metadata_deleted": metadata, "refusals": refusals, "videos": len(results),
	}
	if channelID != "" {
		body["channel_id"] = channelID
	}
	return body, nil
}

func protectVideoMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *protectStorageArgs) (*mcpsdk.CallToolResult, any, error) {
	return protectStorageMCP(dbc, storage.Video)
}

func protectChannelMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *protectStorageArgs) (*mcpsdk.CallToolResult, any, error) {
	return protectStorageMCP(dbc, storage.Channel)
}

func protectStorageMCP(dbc *db.DatabaseConnection, kind storage.Kind) func(context.Context, *mcpsdk.CallToolRequest, *protectStorageArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *protectStorageArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if err := requireStorageAdmin(ctx, dbc); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("video_id or channel_id and protected are required")
		}
		rawID := args.VideoID
		if kind == storage.Channel {
			rawID = args.ChannelID
		}
		id, err := uuid.Parse(rawID)
		if err != nil {
			return nil, nil, fmt.Errorf("valid %s_id is required", kind)
		}
		if err := storage.SetProtected(ctx, dbc, kind, id, args.Protected); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"kind": kind, "id": id.String(), "protected": args.Protected})
	}
}

func listStorageMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *listStorageArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *listStorageArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if err := requireStorageAdmin(ctx, dbc); err != nil {
			return nil, nil, err
		}
		if args == nil {
			args = &listStorageArgs{}
		}
		sortBy := args.Sort
		if sortBy != "bytes" && sortBy != "last_clipped" && sortBy != "name" {
			sortBy = "bytes"
		}
		rows, err := storage.ListChannels(ctx, dbc, sortBy, args.Limit, args.Page)
		if err != nil {
			return nil, nil, err
		}
		cleanup, err := dbc.Queries(ctx).StorageCleanupRecent(ctx)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"channels": rows, "cleanup": cleanup, "sort": sortBy, "page": max(args.Page, 1)})
	}
}

func requireStorageAdmin(ctx context.Context, dbc *db.DatabaseConnection) error {
	if err := requireDatabase(dbc); err != nil {
		return err
	}
	token := tokenFrom(ctx)
	if token == nil {
		return fmt.Errorf("administrator token required")
	}
	return runtimecfg.RequireAdmin(ctx, dbc, token.UserID)
}
