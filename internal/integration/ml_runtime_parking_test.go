//go:build integration

package integration

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/archive"
)

func TestRuntimeProbeParksAndReleasesJobsWithoutCountingAttempts(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	assetsVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	failedVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	cancelledVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	backoffVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	freshVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'runtime parking fixture','file','/fixture.mp4')", video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	for _, id := range []pgtype.UUID{assetsVideo, failedVideo, cancelledVideo, backoffVideo, freshVideo} {
		if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'runtime parking fixture','file','/fixture.mp4')", id, id.String(), user); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,priority,attempts,failure_count)
		VALUES($1,'diarize','queued',10,17,2)`, video); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		video  pgtype.UUID
		status string
	}{{assetsVideo, "waiting_assets"}, {failedVideo, "failed"}, {cancelledVideo, "cancelled"}} {
		if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,priority,last_error)
			VALUES($1,'voice_match',$2,10,'operator state')`, fixture.video, fixture.status); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,priority,last_error,wait_reason)
		VALUES($1,'voice_match','retry_wait',10,'ollama retry','backoff')`, backoffVideo); err != nil {
		t.Fatal(err)
	}
	down := []archive.RuntimeObservation{{Name: "diarize", Status: "down", LastError: "diarize runtime is down: connection refused"}}
	var parkedAt time.Time
	var downSince time.Time
	for tick := 1; tick <= 10; tick++ {
		if err := archive.RecordRuntimeHealthTx(ctx, tx, down, archive.RuntimeJobUpdate{}); err != nil {
			t.Fatalf("down tick %d: %v", tick, err)
		}
		var status, reason, parked string
		var attempts, failures int32
		if err := tx.QueryRow(ctx, `SELECT status,wait_reason,parked_by_runtime,attempts,failure_count
			FROM ml_jobs WHERE video_id=$1 AND kind='diarize'`, video).Scan(&status, &reason, &parked, &attempts, &failures); err != nil {
			t.Fatal(err)
		}
		if tick == 1 && status != "queued" {
			t.Fatalf("first down probe parked early: status=%s", status)
		}
		if tick >= 2 && (status != "waiting_model" || reason != "runtime_down" || parked != "diarize") {
			t.Fatalf("tick %d did not park job: status=%s reason=%q runtime=%q", tick, status, reason, parked)
		}
		if attempts != 17 || failures != 2 {
			t.Fatalf("tick %d changed counts: attempts=%d failures=%d", tick, attempts, failures)
		}
		var currentDownSince time.Time
		if err := tx.QueryRow(ctx, `SELECT down_since FROM ml_runtime_health WHERE kind='diarize'`).Scan(&currentDownSince); err != nil {
			t.Fatal(err)
		}
		if tick == 1 {
			downSince = currentDownSince
		} else if !currentDownSince.Equal(downSince) {
			t.Fatalf("down_since moved during repeated outage probes: %s to %s", downSince, currentDownSince)
		}
		var updatedAt time.Time
		if err := tx.QueryRow(ctx, `SELECT updated_at FROM ml_jobs WHERE video_id=$1 AND kind='diarize'`, video).Scan(&updatedAt); err != nil {
			t.Fatal(err)
		}
		if tick == 2 {
			parkedAt = updatedAt
		} else if tick > 2 && !updatedAt.Equal(parkedAt) {
			t.Fatalf("repeated down probe rewrote parked job: updated_at moved from %s to %s", parkedAt, updatedAt)
		}
	}
	for _, fixture := range []struct {
		video  pgtype.UUID
		status string
	}{{assetsVideo, "waiting_assets"}, {failedVideo, "failed"}, {cancelledVideo, "cancelled"}} {
		var status, parked string
		if err := tx.QueryRow(ctx, `SELECT status,parked_by_runtime FROM ml_jobs WHERE video_id=$1 AND kind='voice_match'`, fixture.video).Scan(&status, &parked); err != nil {
			t.Fatal(err)
		}
		if status != fixture.status || parked != "" {
			t.Fatalf("runtime parking changed %s user state: status=%s runtime=%q", fixture.status, status, parked)
		}
	}
	var backoffStatus, backoffReason, backoffRuntime string
	if err := tx.QueryRow(ctx, `SELECT status,wait_reason,parked_by_runtime FROM ml_jobs WHERE video_id=$1 AND kind='voice_match'`, backoffVideo).Scan(&backoffStatus, &backoffReason, &backoffRuntime); err != nil {
		t.Fatal(err)
	}
	if backoffStatus != "waiting_model" || backoffReason != "runtime_down" || backoffRuntime != "diarize" {
		t.Fatalf("runnable backoff row not tagged for runtime: status=%s reason=%q runtime=%q", backoffStatus, backoffReason, backoffRuntime)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,priority) VALUES($1,'diarize','queued',20)`, freshVideo); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx).WithTx(tx)
	if _, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "runtime-down-new-job", Kinds: []string{"diarize"}, SlotLimit: 2}); err == nil {
		t.Fatal("freshly enqueued row was claimable during established runtime outage")
	}
	if err := archive.RecordRuntimeHealthTx(ctx, tx, down, archive.RuntimeJobUpdate{}); err != nil {
		t.Fatal(err)
	}
	var freshStatus, freshRuntime string
	if err := tx.QueryRow(ctx, `SELECT status,parked_by_runtime FROM ml_jobs WHERE video_id=$1 AND kind='diarize'`, freshVideo).Scan(&freshStatus, &freshRuntime); err != nil {
		t.Fatal(err)
	}
	if freshStatus != "waiting_model" || freshRuntime != "diarize" {
		t.Fatalf("fresh row not parked on next probe: status=%s runtime=%q", freshStatus, freshRuntime)
	}
	// A worker may report the runtime error before the supervisor has a
	// chance to tag the failing claim and its kind-wide cooldown.
	if _, err := tx.Exec(ctx, `UPDATE ml_jobs SET parked_by_runtime='', wait_reason='runtime_down',
		last_error='waiting_model: diarize runtime is down: timeout' WHERE video_id=$1`, freshVideo); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE ml_jobs SET parked_by_runtime='', wait_reason='', last_error=''
		WHERE video_id=$1`, backoffVideo); err != nil {
		t.Fatal(err)
	}
	up := []archive.RuntimeObservation{{Name: "diarize", Status: "up"}}
	if err := archive.RecordRuntimeHealthTx(ctx, tx, up, archive.RuntimeJobUpdate{}); err != nil {
		t.Fatal(err)
	}
	var status, reason, parked string
	if err := tx.QueryRow(ctx, `SELECT status,wait_reason,parked_by_runtime FROM ml_jobs WHERE video_id=$1 AND kind='diarize'`, video).Scan(&status, &reason, &parked); err != nil {
		t.Fatal(err)
	}
	if status != "queued" || reason != "" || parked != "" {
		t.Fatalf("recovery did not release runtime-parked row: status=%s reason=%q runtime=%q", status, reason, parked)
	}
	for _, id := range []pgtype.UUID{freshVideo, backoffVideo} {
		if err := tx.QueryRow(ctx, `SELECT status,wait_reason,parked_by_runtime FROM ml_jobs
			WHERE video_id=$1 AND retry_at <= now()`, id).Scan(&status, &reason, &parked); err != nil {
			t.Fatal(err)
		}
		if status != "queued" || reason != "" || parked != "" {
			t.Fatalf("runtime recovery did not release %s: %s %q %q", id, status, reason, parked)
		}
	}
	var recoveredSince pgtype.Timestamptz
	if err := tx.QueryRow(ctx, `SELECT down_since FROM ml_runtime_health WHERE kind='diarize'`).Scan(&recoveredSince); err != nil {
		t.Fatal(err)
	}
	if recoveredSince.Valid {
		t.Fatalf("recovery retained down_since=%s", recoveredSince.Time)
	}
	q = dbc.Queries(ctx).WithTx(tx)
	if _, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "runtime-recovery", Kinds: []string{"diarize"}, SlotLimit: 1}); err != nil && err != pgx.ErrNoRows {
		t.Fatalf("claim after recovery: %v", err)
	} else if err == pgx.ErrNoRows {
		t.Fatal("runtime-parked row was not claimable after recovery")
	}
}
