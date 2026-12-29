package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/internal/youtube"
)

type authorizeYouTubeRecoveryArgs struct {
	ProjectID string `json:"project_id" jsonschema:"Project with an unknown or stale upload outcome"`
	Reason    string `json:"reason" jsonschema:"Why a new attempt is needed, including how you checked that the prior upload was not accepted; 1 to 4000 characters"`
}

func registerYouTubeRecoveryTool(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "authorize_youtube_upload_recovery",
		Description: "Authorize one recovery attempt for an accessible project's newest ready export. Requires mcp:write and project access. Use after checking an unknown or stale upload outcome; record the check in reason. Does not upload or change visibility. Returns authorized_export_id and allowed_action publish_export_to_youtube; publish that export with the intended privacy and metadata. No browser reauthorization is required. Active transfers and known YouTube video IDs cannot be overridden. Repeated calls do not start transfers; the shared publish tracker consumes permission once. If YouTube accepted the previous upload, reconcile its video ID instead of uploading again.",
	}, authorizeYouTubeRecovery(dbc))
}

func authorizeYouTubeRecovery(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *authorizeYouTubeRecoveryArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *authorizeYouTubeRecoveryArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if args == nil {
			return nil, nil, fmt.Errorf("project_id and reason are required")
		}
		id, err := uuid.Parse(args.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		reason := strings.TrimSpace(args.Reason)
		if reason == "" || len([]rune(reason)) > 4000 {
			return nil, nil, fmt.Errorf("reason must contain 1 to 4000 characters")
		}
		if !stitchDBReady(dbc) {
			return nil, nil, fmt.Errorf("database is required")
		}
		owner := tokenFrom(ctx).UserID
		project := pgtype.UUID{Bytes: id, Valid: true}
		if _, err := stitch.NewStore(dbc).ResolveOwner(ctx, owner, project); err != nil {
			return nil, nil, err
		}
		if _, err := youtube.AuthorizeProjectRecovery(ctx, dbc, owner, project, reason); err != nil {
			return nil, nil, err
		}
		latest, err := dbc.Queries(ctx).LatestReadyYouTubeExport(ctx, project)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"project_id": project.String(), "state": youtube.StateNeedsReconciliation,
			"allowed_action": "publish_export_to_youtube", "authorized_export_id": latest.String(),
			"published": false, "retryable": false,
			"message": "Recovery authorized. Publish authorized_export_id with the intended privacy and metadata to consume this permission once.",
		})
	}
}
