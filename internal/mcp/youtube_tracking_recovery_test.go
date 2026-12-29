package mcp

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestUploadRecoveryStateReportsAuthorizedOlderExport(t *testing.T) {
	now := time.Now()
	oldID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	row := &db.ListNotUploadedRow{
		ExportID:       pgtype.UUID{Bytes: uuid.New(), Valid: true},
		ProjectID:      pgtype.UUID{Bytes: uuid.New(), Valid: true},
		UploadExportID: oldID, UploadStatus: "uploading", ReconcileOpen: true,
		UploadUpdatedAt: pgtype.Timestamptz{Time: now, Valid: true},
	}
	row.RecoveryExportID = row.ExportID
	item := map[string]any{"export_id": row.ExportID.String()}
	addUploadRecoveryState(item, row, now)
	if item["state"] != "needs_reconciliation" || item["upload_status"] != "unknown" || item["allowed_action"] != "publish_export_to_youtube" || item["authorized_export_id"] != row.ExportID.String() || item["upload_export_id"] != oldID.String() || item["export_id"] != row.ExportID.String() {
		t.Fatalf("recovery state=%v", item)
	}
	row.ReconcileOpen = false
	item = map[string]any{}
	addUploadRecoveryState(item, row, now)
	if item["state"] != "already_in_progress" || item["allowed_action"] != "wait" || item["authorized_export_id"] != nil {
		t.Fatalf("active transfer must wait: %v", item)
	}
}
