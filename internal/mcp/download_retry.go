package mcp

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"thirdcoast.systems/rewind/internal/db"
)

type retryDownloadArgs struct {
	JobID string `json:"job_id" jsonschema:"Original download job UUID."`
}

func registerRetryDownloadTool(srv *mcpsdk.Server, dbc *db.DatabaseConnection) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "retry_download",
		Description: "Retry your failed video or playlist download using the original job ID and settings. Queued or processing jobs return their current status. Requires mcp:write.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, args *retryDownloadArgs) (*mcpsdk.CallToolResult, any, error) {
		if err := requireWrite(ctx); err != nil {
			return nil, nil, err
		}
		userID := tokenFrom(ctx).UserID
		if !userID.Valid {
			return nil, nil, errors.New("authentication required")
		}
		id, err := parseUUID(args.JobID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid job_id: %w", err)
		}
		if dbc == nil {
			return nil, nil, errors.New("database is required")
		}
		q, tx, err := dbc.NewWithTX(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer tx.Rollback(ctx)
		job, err := q.LockOwnedDownloadJobForRetry(ctx, &db.LockOwnedDownloadJobForRetryParams{ID: id, ArchivedBy: userID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, errors.New("download job not found")
		}
		if err != nil {
			return nil, nil, err
		}
		if (job.Kind != "video" && job.Kind != "playlist") || db.IsAssetJobParent(job) {
			return nil, nil, errors.New("retry_download requires a video or playlist download job")
		}
		status := job.Status
		switch status {
		case db.JobStatusFailed:
			if err := q.RetryDownloadJob(ctx, id); err != nil {
				return nil, nil, err
			}
			status = db.JobStatusQueued
		case db.JobStatusQueued, db.JobStatusProcessing:
			// Another retry may have already queued this attempt.
		default:
			return nil, nil, fmt.Errorf("cannot retry a %s download", status)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"job_id": id.String(), "status": status, "retried": job.Status == db.JobStatusFailed})
	})
}
