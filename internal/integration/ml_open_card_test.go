//go:build integration

package integration

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestOpenCardNeededRequiresDueVRAMWait(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	activeVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'open-card fixture','file','/fixture.mp4')", video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'open-card active fixture','file','/fixture.mp4')", activeVideo, activeVideo.String(), user); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx).WithTx(tx)
	insertJob := func(kind, status, lastError string, retryAt time.Time) {
		t.Helper()
		if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,priority,last_error,retry_at)
			VALUES($1,$2,$3,10,$4,$5)`, video, kind, status, lastError, retryAt); err != nil {
			t.Fatal(err)
		}
	}
	insertJob("diarize", "waiting_model", "Get http://127.0.0.1:3005/health: connection refused", time.Now().Add(-time.Second))
	needed, err := q.OpenCardNeeded(ctx)
	if err != nil || needed {
		t.Fatalf("sidecar-down diarize should not need the card: needed=%t err=%v", needed, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_runtime_health(kind,retry_at,last_error) VALUES('diarize',now()+interval '1 minute','diarize runtime is down')`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE ml_jobs SET last_error='waiting_model: free VRAM is below 2048 MB' WHERE kind='diarize'`); err != nil {
		t.Fatal(err)
	}
	needed, err = q.OpenCardNeeded(ctx)
	if err != nil || needed {
		t.Fatalf("cooled diarize should not need the card: needed=%t err=%v", needed, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE ml_runtime_health SET retry_at=now()-interval '1 second' WHERE kind='diarize'`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE ml_jobs SET retry_at=now()+interval '1 minute' WHERE kind='diarize'`); err != nil {
		t.Fatal(err)
	}
	needed, err = q.OpenCardNeeded(ctx)
	if err != nil || needed {
		t.Fatalf("not-yet-due diarize should not need the card: needed=%t err=%v", needed, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE ml_jobs SET retry_at=now()-interval '1 second' WHERE kind='diarize'`); err != nil {
		t.Fatal(err)
	}
	needed, err = q.OpenCardNeeded(ctx)
	if err != nil || !needed {
		t.Fatalf("due VRAM-wait diarize should need the card: needed=%t err=%v", needed, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO runtime_settings(key,value) VALUES('ml.paused','true'::jsonb)
		ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`); err != nil {
		t.Fatal(err)
	}
	needed, err = q.OpenCardNeeded(ctx)
	if err != nil || needed {
		t.Fatalf("globally paused diarize should not need the card: needed=%t err=%v", needed, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE runtime_settings SET value='false'::jsonb WHERE key='ml.paused'`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO runtime_settings(key,value) VALUES('ml.concurrent','1'::jsonb)
		ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,priority,locked_at,lease_token)
		VALUES($1,'diarize','processing',10,now(),gen_random_uuid())`, activeVideo); err != nil {
		t.Fatal(err)
	}
	needed, err = q.OpenCardNeeded(ctx)
	if err != nil || needed {
		t.Fatalf("slot-full diarize should not need the card: needed=%t err=%v", needed, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE ml_jobs SET status='succeeded',locked_at=NULL WHERE video_id=$1 AND kind='diarize'`, activeVideo); err != nil {
		t.Fatal(err)
	}
	needed, err = q.OpenCardNeeded(ctx)
	if err != nil || !needed {
		t.Fatalf("available diarize slot should need the card: needed=%t err=%v", needed, err)
	}
	insertJob("transcribe", "waiting_model", "waiting_model: free VRAM is below 4096 MB", time.Now().Add(-time.Second))
	needed, err = q.OpenCardNeeded(ctx)
	if err != nil || !needed {
		t.Fatalf("due VRAM-wait transcribe should need the card: needed=%t err=%v", needed, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE ml_jobs SET status='succeeded' WHERE kind='transcribe'`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,priority,locked_at,lease_token)
		VALUES($1,'transcribe','processing',10,now(),gen_random_uuid())`, activeVideo); err != nil {
		t.Fatal(err)
	}
	needed, err = q.OpenCardNeeded(ctx)
	if err != nil || !needed {
		t.Fatalf("active transcribe should retain the whisper exemption: needed=%t err=%v", needed, err)
	}
}
