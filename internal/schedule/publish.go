package schedule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/youtube"
)

// PublishApproved uploads current approved exports with a rendered cover and
// calendar slot. Failed attempts are scoped to the export and calendar version.
func PublishApproved(ctx context.Context, dbc *db.DatabaseConnection) error {
	if dbc == nil || dbc.Pool == nil {
		return nil
	}
	q := dbc.Queries(ctx)
	if err := youtube.ReconcileAcceptedUploads(ctx, dbc, youtube.Client{}); err != nil {
		slog.Warn("automatic upload readback", "error", err)
	}
	jobs, err := q.ListAutomaticPublishCandidates(ctx)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_, publishErr := youtube.PublishScheduledExport(ctx, dbc, youtube.Client{}, youtube.Export{
			Kind: "stitch", ID: job.ExportID, CreatedBy: job.OwnerID, ProjectID: job.ProjectID,
			Title: job.Title, FilePath: job.FilePath,
		}, job.Kind == "short")
		if publishErr == nil {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var shortsErr youtube.ShortsMediaError
		retryAt := automaticPublishRetryAt(time.Now(), job.Attempts+1, errors.As(publishErr, &shortsErr))
		n, recordErr := q.RecordAutomaticPublishFailure(ctx, &db.RecordAutomaticPublishFailureParams{
			CalendarID: job.CalendarID, CalendarVersion: job.CalendarVersion, ExportID: job.ExportID,
			PublishAt: job.PublishAt, Attempts: job.Attempts + 1, RetryAt: retryAt, Message: publishErr.Error(),
		})
		if recordErr != nil {
			return fmt.Errorf("record automatic publish failure: %w", recordErr)
		}
		if n > 0 {
			slog.Warn("automatic publish failed", "project_id", job.ProjectID.String(),
				"attempt", job.Attempts+1, "will_retry", retryAt.Valid, "error", publishErr)
		}
	}
	return nil
}

func automaticPublishRetryAt(now time.Time, attempts int32, terminal bool) pgtype.Timestamptz {
	if terminal {
		return pgtype.Timestamptz{}
	}
	delay := 15 * time.Minute * (1 << min(max(attempts-1, 0), 4))
	return pgtype.Timestamptz{Time: now.Add(delay), Valid: true}
}
