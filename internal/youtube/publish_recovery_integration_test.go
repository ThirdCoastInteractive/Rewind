//go:build integration

package youtube

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestPendingUploadAuthorizationRecovery(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := youtubeTrackingTestDB(t, ctx)
	q := dbc.Queries(ctx)
	oldID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	newID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	for _, id := range []pgtype.UUID{oldID, newID} {
		if _, err := dbc.Exec(ctx, "INSERT INTO stitch_jobs(id,created_by,project_id,title,status,file_path) VALUES($1,$2,$3,'recovery','ready','/exports/recovery.mp4')", id, owner, project); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Exec(ctx, "UPDATE stitch_jobs SET superseded_at=now() WHERE id=$1", oldID); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, "INSERT INTO youtube_uploads(export_kind,export_id,project_id,status,file_size_bytes,file_modified_at_ns,updated_at) VALUES('stitch',$1,$2,'uploading',16,1,now()-interval '7 hours')", oldID, project); err != nil {
		t.Fatal(err)
	}
	_, err := q.AuthorizeYouTubeReconcile(ctx, &db.AuthorizeYouTubeReconcileParams{
		PersonID: owner, Reason: "checked remote upload", ExportKind: "stitch", ExportID: oldID, ProjectID: project,
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "stitch", ExportID: oldID})
	if err != nil || row.Status != "unknown" || row.ReconcileConsumedAt.Valid {
		t.Fatalf("authorization must remain recoverable: row=%+v err=%v", row, err)
	}

	// The latest render must expose the older export that actually blocks it.
	rows, err := q.ListNotUploaded(ctx, &db.ListNotUploadedParams{UserID: owner, RowLimit: 100})
	if err != nil || len(rows) != 1 || rows[0].ExportID != newID || rows[0].UploadExportID != oldID || rows[0].UploadStatus != "unknown" || !rows[0].ReconcileOpen {
		t.Fatalf("latest export hid its project blocker: rows=%+v err=%v", rows, err)
	}
	hidden, err := q.ListNotUploaded(ctx, &db.ListNotUploadedParams{UserID: owner, RowLimit: 100, HideInflight: true})
	if err != nil || len(hidden) != 0 {
		t.Fatalf("blocked export appeared ready: rows=%+v err=%v", hidden, err)
	}
	oldExport := Export{Kind: "stitch", ID: oldID, ProjectID: project}
	held, claimed, _, _, err := beginPublish(ctx, q, oldExport, "private", "", fileFingerprint{Size: 16, ModifiedAt: time.Now()}, nil, time.Now())
	if err != nil || claimed || held["authorized_export_id"] != newID.String() || held["allowed_action"] != "publish_export_to_youtube" {
		t.Fatalf("old render did not point to newest authorized recovery: result=%v claimed=%v err=%v", held, claimed, err)
	}
	newExport := Export{Kind: "stitch", ID: newID, ProjectID: project}
	_, claimed, _, _, err = beginPublish(ctx, q, newExport, "private", "", fileFingerprint{}, fmt.Errorf("file missing"), time.Now())
	if err == nil || claimed {
		t.Fatal("missing file consumed recovery")
	}
	if _, err := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "stitch", ExportID: newID}); !isNoRows(err) {
		t.Fatalf("failed preflight created a claim: %v", err)
	}

	// Reproduce a row left by the old code: authorization refreshed updated_at
	// but never consumed permission or started a transfer.
	if _, err := dbc.Exec(ctx, "UPDATE youtube_uploads SET status='uploading',updated_at=now() WHERE export_id=$1", oldID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.LockOldestYouTubeHold(ctx, project); err != nil {
		t.Fatalf("legacy open authorization disappeared from recovery: %v", err)
	}
	var claimedCount atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, claimed, _, _, err := beginPublish(ctx, q, newExport, "public", "", fileFingerprint{Size: 16, ModifiedAt: time.Now()}, nil, time.Now())
			if err != nil {
				t.Errorf("claim: %v", err)
			} else if claimed {
				claimedCount.Add(1)
			} else if result["state"] != StateAlreadyInProgress {
				t.Errorf("competing claim must wait: %v", result)
			}
		}()
	}
	wg.Wait()
	if claimedCount.Load() != 1 {
		t.Fatalf("one authorization started %d attempts", claimedCount.Load())
	}
	row, err = q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "stitch", ExportID: newID})
	if err != nil || row.Status != "uploading" || !row.ReconcileConsumedAt.Valid || row.ReconcileAuthorizedBy != owner {
		t.Fatalf("permission was not consumed exactly once: row=%+v err=%v", row, err)
	}
	old, err := q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "stitch", ExportID: oldID})
	if err != nil || old.Status != "failed" || !old.ReconcileConsumedAt.Valid || old.LastError != "Replaced by authorized recovery using export "+newID.String() {
		t.Fatalf("older hold still blocks the project: row=%+v err=%v", old, err)
	}
	// A late result from the retired attempt must not overwrite the new claim.
	if err := markUploadOutcome(ctx, q, oldExport, "unknown", "old-video", "", "late callback"); err != nil {
		t.Fatal(err)
	}
	old, err = q.GetYouTubeUploadByExport(ctx, &db.GetYouTubeUploadByExportParams{ExportKind: "stitch", ExportID: oldID})
	if err != nil || old.Status != "failed" || old.YoutubeVideoID != "" {
		t.Fatalf("late callback revived old upload: %+v %v", old, err)
	}
	if err := markUploadOutcome(ctx, q, newExport, "failed", "", "", "local retryable failure"); err != nil {
		t.Fatal(err)
	}
	held, claimed, _, _, err = beginPublish(ctx, q, oldExport, "private", "", fileFingerprint{Size: 16, ModifiedAt: time.Now()}, nil, time.Now())
	if err != nil || claimed || held["latest_export_id"] != newID.String() {
		t.Fatalf("old file could restart after recovery: %v %v", held, err)
	}
}
