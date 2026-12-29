package stitch_api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func stitchRenderUploadViews(ctx context.Context, dbc *db.DatabaseConnection, jobs []stitch.RenderJob) (map[string]templates.YouTubeUploadView, error) {
	views := make(map[string]templates.YouTubeUploadView, len(jobs))
	ids := make([]pgtype.UUID, 0, len(jobs))
	for _, job := range jobs {
		if !job.ID.Valid {
			return nil, fmt.Errorf("Stitch render job has invalid ID")
		}
		ids = append(ids, job.ID)
	}
	if len(ids) == 0 {
		return views, nil
	}
	rows, err := dbc.Queries(ctx).ListYouTubeUploadsByExportIDs(ctx, &db.ListYouTubeUploadsByExportIDsParams{ExportKind: "stitch", ExportIds: ids})
	if err != nil {
		return nil, fmt.Errorf("list Stitch render job YouTube uploads: %w", err)
	}
	for _, row := range rows {
		views[row.ExportID.String()] = templates.YouTubeUploadFromDB(row)
	}
	return views, nil
}

func stitchRenderJobsSignature(jobs []stitch.RenderJob, uploads map[string]templates.YouTubeUploadView) string {
	var signature strings.Builder
	for _, job := range jobs {
		uploadJSON, _ := json.Marshal(uploads[job.ID.String()])
		fmt.Fprintf(&signature, "%s:%s:%d:%s:%s|", job.ID.String(), job.Status, job.Progress, job.Error, uploadJSON)
	}
	return signature.String()
}
