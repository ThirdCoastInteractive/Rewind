package mcp

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

type forkStitchArgs struct {
	ProjectID string `json:"project_id" jsonschema:"Owned stitch project to copy."`
}

func registerStitchForkTool(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "fork_stitch_project",
		Description: "Copy an owned stitch project, including clips, crops, tracks, automation, markers, and the master bus. The copy is titled with (copy) and forked_from the original, so retiming it is not existing_work against the original, its other forks, or forks of those forks. Media bytes, exports, history, and folders are not copied. Requires mcp:write.",
	}, forkStitchProjectMCP(dbc))
}

func forkStitchProjectMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *forkStitchArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in *forkStitchArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		token := tokenFrom(ctx)
		if token == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		projectID, err := uuid.Parse(in.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		id, err := stitch.NewStore(dbc).CopySharedBy(ctx, token.UserID, pgtype.UUID{Bytes: projectID, Valid: true}, clippingAgent(ctx))
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{
			"project_id":  uuid.UUID(id.Bytes).String(),
			"forked_from": projectID.String(),
			"created_by":  clippingAgent(ctx),
		})
	}
}
