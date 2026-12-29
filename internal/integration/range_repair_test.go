//go:build integration

package integration

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
)

// Run against a fresh disposable database. The service commits transactions,
// so an outer rollback would not isolate this test.
func TestRangeRepairDisposableDB(t *testing.T) {
	dsn := os.Getenv("REWIND_RANGE_DISPOSABLE_DSN")
	if dsn == "" {
		t.Skip("set REWIND_RANGE_DISPOSABLE_DSN to a new empty database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var empty bool
	if err := pool.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname='public')`).Scan(&empty); err != nil || !empty {
		t.Fatalf("expected empty test database, err=%v", err)
	}
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	user, video := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	exec("INSERT INTO videos(id,src,archived_by,title,media,video_path,duration_seconds) VALUES($1,$2,$3,'repair fixture','video','/fixture.mp4',120)", video, video.String(), user)
	q := dbc.Queries(ctx)
	r := transcription.RepairRange{Start: 0, End: 30, Instructions: " use names "}
	if _, err := r.Prepare(ctx, q, video); !errors.Is(err, transcription.ErrNoTranscript) {
		t.Fatalf("missing transcript: %v", err)
	}
	exec(`INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','vtt','first','original raw','[{"start":0,"end":120,"text":"first"}]')`, video)
	exec(`UPDATE ml_jobs SET status='succeeded' WHERE video_id=$1 AND kind='transcribe'`, video)
	plan, err := r.Prepare(ctx, q, video)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE video_transcripts SET text='corrected' WHERE video_id=$1`, video)
	if _, err := transcription.QueueRangeRepair(ctx, dbc, plan); !errors.Is(err, transcription.ErrTranscriptChanged) {
		t.Fatalf("stale plan %v", err)
	}
	plan, err = r.Prepare(ctx, q, video)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := transcription.QueueRangeRepair(ctx, dbc, plan)
			results <- err
		}()
	}
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, transcription.ErrRangeBusy) || b == nil && errors.Is(a, transcription.ErrRangeBusy)) {
		t.Fatalf("concurrent queue %v %v", a, b)
	}
	var job pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM ml_jobs WHERE video_id=$1 AND repair_transcript AND retry_instructions='use names' AND transcript_hash=transcript_fingerprint($1)`, video).Scan(&job); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO transcript_repair_backups(job_id,transcript) SELECT $1,to_jsonb(t) FROM video_transcripts t WHERE t.video_id=$2`, job, video)
	exec(`UPDATE video_transcripts SET text='replacement',raw='' WHERE video_id=$1`, video)
	restore, err := transcription.PreviewTranscriptRestore(ctx, dbc, video, job, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restore.Confirm(ctx, dbc, video); err != nil {
		t.Fatal(err)
	}
	var text, raw string
	if err := pool.QueryRow(ctx, `SELECT text,raw FROM video_transcripts WHERE video_id=$1`, video).Scan(&text, &raw); err != nil || text != "corrected" || raw != "original raw" {
		t.Fatalf("restore text=%q raw=%q err=%v", text, raw, err)
	}
}
