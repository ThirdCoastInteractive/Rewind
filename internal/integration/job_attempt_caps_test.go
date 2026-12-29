//go:build integration

package integration

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestDownloadAndStitchClaimCapsTerminalizeQueuedRows(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	var downloadID pgtype.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO download_jobs(url,archived_by,status,attempts,last_error)
		VALUES('https://example.invalid/video', $1, 'queued', 5, 'download failed') RETURNING id`, user).Scan(&downloadID); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx).WithTx(tx)
	if _, err := q.DequeueDownloadJob(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("capped download claim error=%v, want no rows", err)
	}
	download, err := q.GetDownloadJobByID(ctx, downloadID)
	if err != nil {
		t.Fatal(err)
	}
	if download.Status != "failed" || download.LastError == nil || *download.LastError != "download failed; attempt cap reached before claim" {
		t.Fatalf("download status/error=(%q,%v), cap should terminalize while preserving reason", download.Status, download.LastError)
	}
	var stitchID pgtype.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO stitch_jobs(created_by,title,status,attempts,last_error)
		VALUES($1,'capped fixture','queued',5,'render failed') RETURNING id`, user).Scan(&stitchID); err != nil {
		t.Fatal(err)
	}
	workerID := "attempt-cap-test"
	if _, err := q.FindAndLockPendingStitchJob(ctx, &workerID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("capped stitch claim error=%v, want no rows", err)
	}
	var status, lastError string
	if err := tx.QueryRow(ctx, `SELECT status,last_error FROM stitch_jobs WHERE id=$1`, stitchID).Scan(&status, &lastError); err != nil {
		t.Fatal(err)
	}
	if status != "error" || lastError != "render failed; attempt cap reached before claim" {
		t.Fatalf("stitch status/error=(%q,%q), want error with preserved reason and cap", status, lastError)
	}
}
