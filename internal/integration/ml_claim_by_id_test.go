//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAnalysisClaimMLJobByIDWhilePaused(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := dbc.Queries(ctx).WithTx(tx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	createJob := func(status string) pgtype.UUID {
		t.Helper()
		video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'claim fixture','file','/fixture.mp4')", video, video.String(), user); err != nil {
			t.Fatal(err)
		}
		seedContextClaimPrerequisites(t, ctx, tx, video)
		job := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := tx.Exec(ctx, "INSERT INTO ml_jobs(id,video_id,kind,status,attempts,retry_at) VALUES($1,$2,'context_windows',$3,0,now()+interval '1 hour')", job, video, status); err != nil {
			t.Fatal(err)
		}
		return job
	}
	selected := createJob("queued")
	unrelated := createJob("queued")
	eligible := []pgtype.UUID{createJob("paused"), createJob("waiting_model"), createJob("waiting_assets"), createJob("retry_wait")}
	ineligible := map[string]pgtype.UUID{}
	for _, status := range []string{"processing", "succeeded", "failed", "cancelled", "superseded"} {
		ineligible[status] = createJob(status)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO runtime_settings(key,value) VALUES('ml.paused','true'::jsonb) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "pause-regression", Kinds: []string{"context_windows"}, SlotLimit: 1}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("normal claim ignored global pause: %v", err)
	}

	claim := func(id pgtype.UUID) {
		t.Helper()
		job, err := q.ClaimMLJobByID(ctx, &db.ClaimMLJobByIDParams{ID: id, WorkerID: "manual-regression"})
		if err != nil {
			t.Fatalf("claim selected job %s: %v", id, err)
		}
		if job.ID != id || job.Status != "processing" || job.Attempts != 1 || !job.LockedAt.Valid || !job.LeaseToken.Valid {
			t.Fatalf("claim did not install fresh processing lease: id=%v status=%s attempts=%d locked=%v token=%v", job.ID, job.Status, job.Attempts, job.LockedAt.Valid, job.LeaseToken.Valid)
		}
		if job.LockedBy != "manual-regression" {
			t.Fatalf("claim locked by %q", job.LockedBy)
		}
	}
	claim(selected)
	for _, id := range eligible {
		claim(id)
	}
	for status, id := range ineligible {
		if _, err := q.ClaimMLJobByID(ctx, &db.ClaimMLJobByIDParams{ID: id, WorkerID: "manual-regression"}); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("claim of %s job should be refused: %v", status, err)
		}
	}
	for _, id := range append([]pgtype.UUID{unrelated}, eligible...) {
		var status, lockedBy string
		var attempts int32
		var lease pgtype.UUID
		if err := tx.QueryRow(ctx, "SELECT status,attempts,locked_by,lease_token FROM ml_jobs WHERE id=$1", id).Scan(&status, &attempts, &lockedBy, &lease); err != nil {
			t.Fatal(err)
		}
		want := "queued"
		if id != unrelated {
			// Eligible rows were changed only because they were explicitly selected above.
			want = "processing"
		}
		if status != want {
			t.Errorf("unexpected state for explicitly/unselected job %s: got %s want %s", id, status, want)
		}
		if id == unrelated && (attempts != 0 || lockedBy != "" || lease.Valid) {
			t.Errorf("unrelated job was touched by selected claim: attempts=%d locked_by=%q lease=%v", attempts, lockedBy, lease.Valid)
		}
	}
	for status, id := range ineligible {
		var got string
		if err := tx.QueryRow(ctx, "SELECT status FROM ml_jobs WHERE id=$1", id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != status {
			t.Errorf("refused %s job changed to %s", status, got)
		}
	}
	var pauseValue bool
	if err := tx.QueryRow(ctx, "SELECT value::boolean FROM runtime_settings WHERE key='ml.paused'").Scan(&pauseValue); err != nil || !pauseValue {
		t.Fatalf("explicit claim changed global pause flag: paused=%v err=%v", pauseValue, err)
	}
}
