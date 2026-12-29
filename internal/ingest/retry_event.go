package ingest

import (
	"context"
	"log/slog"
	"strings"

	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/db"
)

func failExcessiveRetryIngest(ctx context.Context, dbc *db.DatabaseConnection, periodic bool) {
	if dbc == nil {
		return
	}
	prefix := ""
	if periodic {
		prefix = "periodic: "
	}
	rows, err := dbc.Queries(ctx).FailExcessiveRetryIngestJobs(ctx)
	if err != nil {
		slog.Error(prefix+"failed to fail excessive retry ingest jobs", "error", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	slog.Warn(prefix+"permanently failed ingest jobs exceeding max retries", "count", len(rows))
	noteExhaustedIngestFailures(ctx, dbc.Queries(ctx), rows)
}

func noteExhaustedIngestFailures(ctx context.Context, q *db.Queries, rows []*db.FailExcessiveRetryIngestJobsRow) {
	if q == nil || ctx.Err() != nil {
		return
	}
	for _, row := range rows {
		if row == nil || !exhaustedIngestIsDownloadFailure(row.AssetScope, row.Kind) {
			continue
		}
		if err := clipready.RecordDownloadFailed(ctx, q, row.VideoID, row.DownloadJobID, row.URL, "exceeded maximum retry attempts"); err != nil {
			slog.Warn("record download failure", "download_job_id", row.DownloadJobID, "error", err)
		}
	}
}

func exhaustedIngestIsDownloadFailure(assetScope *string, kind string) bool {
	if assetScope != nil && strings.TrimSpace(*assetScope) != "" {
		return false
	}
	kind = strings.TrimSpace(kind)
	return kind == "" || kind == "video"
}
