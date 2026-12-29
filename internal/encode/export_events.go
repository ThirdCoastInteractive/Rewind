package encode

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/webhooks"
)

func noteStitchExport(ctx context.Context, q *db.Queries, jobID pgtype.UUID, renderKind string, ready bool, size int64, duration *float64, errMsg string) {
	if q == nil || !jobID.Valid {
		return
	}
	if renderKind != "" && renderKind != "export" {
		return
	}
	data := map[string]any{"export_id": uuidString(jobID)}
	if projectID, err := q.StitchJobProjectID(ctx, jobID); err == nil && projectID.Valid {
		data["project_id"] = uuidString(projectID)
	}
	eventType := webhooks.EventExportFailed
	if ready {
		eventType = webhooks.EventExportCompleted
		data["file_url"] = "/api/stitch/" + uuidString(jobID) + "/stream"
		data["size"] = size
		if duration != nil {
			data["duration"] = *duration
		}
	} else if errMsg != "" {
		data["error"] = errMsg
	}
	if !ready && skipExportFailure(ctx, q, jobID, errMsg) {
		return
	}
	if err := webhooks.Publish(ctx, q, eventType, pgtype.UUID{}, data); err != nil {
		slog.Warn("export event", "export_id", uuidString(jobID), "error", err)
	}
}

func noteClipExport(ctx context.Context, q *db.Queries, exportID pgtype.UUID, ready bool, size int64, duration *float64, errMsg string) {
	if q == nil || !exportID.Valid {
		return
	}
	data := map[string]any{"export_id": uuidString(exportID)}
	eventType := webhooks.EventExportFailed
	if ready {
		eventType = webhooks.EventExportCompleted
		data["file_url"] = "/api/clip-exports/" + uuidString(exportID) + "/download"
		data["size"] = size
		if duration != nil {
			data["duration"] = *duration
		}
	} else if errMsg != "" {
		data["error"] = errMsg
	}
	if !ready && exportFailureRecorded(ctx, q, exportID, errMsg) {
		return
	}
	if err := webhooks.Publish(ctx, q, eventType, pgtype.UUID{}, data); err != nil {
		slog.Warn("export event", "export_id", uuidString(exportID), "error", err)
	}
}

// skipExportFailure stops a repeat export.failed and a failure past the shared budget.
// A lookup or budget error skips the insert. Delivery retries are unchanged.
func skipExportFailure(ctx context.Context, q *db.Queries, jobID pgtype.UUID, errMsg string) bool {
	if q == nil || !jobID.Valid {
		return true
	}
	class, cap := classifyExportError(errMsg)
	row, err := q.NoteStitchExportAttempt(ctx, &db.NoteStitchExportAttemptParams{
		JobID:        jobID,
		FailureClass: class,
		ErrorText:    errMsg,
		Cap:          int32(cap),
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("export attempt budget", "export_id", uuidString(jobID), "error", err)
			return true
		}
	} else if row != nil && row.OldStatus == "needs_attention" {
		return true
	} else if row != nil && row.Status == "needs_attention" {
		if markErr := q.MarkExportNeedsAttention(ctx, &db.MarkExportNeedsAttentionParams{JobID: jobID, ErrorText: errMsg}); markErr != nil {
			slog.Warn("export needs attention", "export_id", uuidString(jobID), "error", markErr)
		}
	}
	return exportFailureRecorded(ctx, q, jobID, errMsg)
}

func exportFailureRecorded(ctx context.Context, q *db.Queries, exportID pgtype.UUID, errMsg string) bool {
	if q == nil || !exportID.Valid {
		return true
	}
	recorded, err := q.ExportFailureAlreadyRecorded(ctx, &db.ExportFailureAlreadyRecordedParams{
		ExportID: uuidString(exportID),
		Error:    errMsg,
	})
	if err != nil {
		slog.Warn("export failure lookup", "export_id", uuidString(exportID), "error", err)
		return true
	}
	return recorded
}
