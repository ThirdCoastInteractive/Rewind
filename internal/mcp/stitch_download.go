package mcp

import (
	"context"
	"fmt"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"os"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/publicurl"
	"thirdcoast.systems/rewind/internal/stitch"
	"time"
)

func getExportDownloadMCP(dbc *db.DatabaseConnection) func(context.Context, *mcpsdk.CallToolRequest, *stitchRenderStatusArgs) (*mcpsdk.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, a *stitchRenderStatusArgs) (*mcpsdk.CallToolResult, any, error) {
		tok := tokenFrom(ctx)
		if tok == nil {
			return nil, nil, fmt.Errorf("authentication required")
		}
		if a == nil || dbc == nil {
			return nil, nil, fmt.Errorf("project_id and job_id are required")
		}
		project, err := parseUUID(a.ProjectID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid project_id")
		}
		id, err := parseUUID(a.JobID)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid job_id")
		}
		job, err := stitch.NewStore(dbc).GetRenderJob(ctx, tok.UserID, id)
		if err != nil {
			return nil, nil, err
		}
		if !job.ProjectID.Valid || job.ProjectID != project {
			return nil, nil, fmt.Errorf("render job does not belong to project")
		}
		if job.Status != "ready" {
			return nil, nil, fmt.Errorf("render job is not ready")
		}
		info, err := os.Stat(job.FilePath)
		if err != nil || !info.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("export file unavailable")
		}
		now := time.Now()
		signed, err := SignStitchDownloadURL(id.String(), job.Kind, now)
		if err != nil {
			return nil, nil, err
		}
		absolute, err := absoluteStitchURL(signed)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"url": absolute, "expires_at": now.Add(stitchFrameURLTTL).Unix(), "mime": job.MIME, "bytes": info.Size()})
	}
}

func absoluteStitchURL(relative string) (string, error) { return publicurl.Absolute(relative) }
