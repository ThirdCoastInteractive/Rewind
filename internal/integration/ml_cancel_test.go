//go:build integration

package integration

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestCancelledMLJobCannotPublishOrReturnFromMaintenance(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tx, err := dbc.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := dbc.Queries(ctx).WithTx(tx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	lease := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = tx.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')`, user, user.String()); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'cancel fixture')`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status,lease_token,locked_by,locked_at)
        VALUES($1,$2,'transcribe','processing',$3,'cancel-test',now())`, id, video, lease); err != nil {
		t.Fatal(err)
	}
	if n, err := q.CancelMLJob(ctx, id); err != nil || n != 1 {
		t.Fatalf("cancel rows=%d err=%v", n, err)
	}
	if _, err := q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: id, LeaseToken: lease}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("cancelled publication lock: %v", err)
	}
	if err := q.FinishMLJob(ctx, &db.FinishMLJobParams{ID: id, Status: "succeeded", LeaseToken: lease}); err != nil {
		t.Fatal(err)
	}
	if err := q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{VideoID: video, Kind: "transcribe"}); err != nil {
		t.Fatal(err)
	}
	if err := q.ReleaseProcessingMLJobs(ctx); err != nil {
		t.Fatal(err)
	}
	if err := q.RecoverStuckMLJobs(ctx); err != nil {
		t.Fatal(err)
	}
	row, err := q.GetMLJob(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "cancelled" || row.LeaseToken.Valid || row.LockedAt.Valid {
		t.Fatalf("cancel was resurrected: %+v", row)
	}
	if _, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "cancel-test", Kinds: []string{"transcribe"}, SlotLimit: 1}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("maintenance claimed cancelled work: %v", err)
	}
	if n, err := q.RetryMLJob(ctx, id); err != nil || n != 1 {
		t.Fatalf("explicit retry rows=%d err=%v", n, err)
	}
	row, err = q.GetMLJob(ctx, id)
	if err != nil || row.Status != "queued" {
		t.Fatalf("explicit retry status=%v err=%v", row, err)
	}
}
