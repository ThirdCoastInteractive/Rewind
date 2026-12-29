package content

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

func youtubeUploadView(row *db.YoutubeUpload) templates.YouTubeUploadView {
	return templates.YouTubeUploadFromDB(row)
}

func listYouTubeUploadViews(ctx context.Context, dbc *db.DatabaseConnection, kind string, ids []pgtype.UUID) (map[string]templates.YouTubeUploadView, error) {
	views := make(map[string]templates.YouTubeUploadView, len(ids))
	if len(ids) == 0 {
		return views, nil
	}
	rows, err := dbc.Queries(ctx).ListYouTubeUploadsByExportIDs(ctx, &db.ListYouTubeUploadsByExportIDsParams{ExportKind: kind, ExportIds: ids})
	if err != nil {
		return nil, fmt.Errorf("list YouTube upload status for %s exports: %w", kind, err)
	}
	for _, row := range rows {
		views[row.ExportID.String()] = youtubeUploadView(row)
	}
	return views, nil
}
