package mcp

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/download"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

type cancelDownloadArgs struct {
	JobID string `json:"job_id" jsonschema:"Download job UUID to cancel."`
}

func registerCancelDownloadTool(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "cancel_download",
		Description: "Cancel an owned queued or processing download. Cancellation is durable, stops the worker, and removes only that job's temporary spool directory. Stop-and-keep captures use their separate finish action. Requires mcp:write.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *cancelDownloadArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		if dbc == nil {
			return nil, nil, fmt.Errorf("database is required")
		}
		token := tokenFrom(ctx)
		if token == nil || !token.UserID.Valid {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if args == nil {
			return nil, nil, fmt.Errorf("job_id is required")
		}
		var jobID pgtype.UUID
		if err := jobID.Scan(args.JobID); err != nil || !jobID.Valid {
			return nil, nil, fmt.Errorf("job_id must be a UUID")
		}
		admin := runtimecfg.RequireAdmin(ctx, dbc, token.UserID) == nil
		transitioned, err := download.CancelJob(ctx, dbc.Queries(ctx), jobID, token.UserID, admin)
		if err != nil {
			return nil, nil, err
		}
		state := "already_cancelled"
		if transitioned {
			state = "cancelled"
		}
		return jsonResult(map[string]any{"job_id": jobID.String(), "status": state})
	})
}
