//go:build integration

package encode

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
)

func TestFindAndLockPendingStitchJobFairness(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{
		DatabaseDSN:     "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable",
		DatabaseRetries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE stitch_jobs (LIKE public.stitch_jobs INCLUDING DEFAULTS) ON COMMIT DROP`); err != nil {
		t.Fatal(err)
	}

	owner := uuid.New()
	base := time.Now().Add(-time.Hour)
	jobs := []struct {
		name      string
		kind      string
		priority  int
		createdAt time.Time
		duration  *float64
		startUS   *int64
		endUS     *int64
		short     bool
		hold      string
	}{
		{name: "held-export", kind: "export", priority: 1, createdAt: base, duration: float64Ref(10), hold: "word time missing"},
		{name: "urgent-frame", kind: "frame", priority: 10, createdAt: base},
		{name: "old-frame", kind: "frame", priority: 100, createdAt: base.Add(time.Minute), startUS: int64Ref(1_000_000), endUS: int64Ref(1_000_001)},
		{name: "old-preview", kind: "preview", priority: 100, createdAt: base.Add(2 * time.Minute), duration: float64Ref(15)},
		{name: "long-export", kind: "export", priority: 100, createdAt: base.Add(3 * time.Minute), duration: float64Ref(120)},
		{name: "short-export", kind: "export", priority: 100, createdAt: base.Add(4 * time.Minute), duration: float64Ref(30), short: true},
	}
	for _, job := range jobs {
		if _, err := tx.Exec(ctx, `INSERT INTO stitch_jobs(
			id, created_by, created_by_agent, title, format, quality, segments, global_filters, status,
			priority, is_short, hold_reason, attempts, updated_at, document_snapshot, render_options,
			render_kind, range_start_us, range_end_us, duration_seconds, created_at
		) VALUES ($1,$2,'test',$3,'mp4','high','[]','[]','queued',$4,$5,$6,0,now(),
			'{"width":1920,"height":1080}'::jsonb,'{"width":1920,"height":1080}'::jsonb,
			$7,$8,$9,$10,$11)`, uuid.New(), owner, job.name, job.priority, job.short, job.hold,
			job.kind, job.startUS, job.endUS, job.duration, job.createdAt); err != nil {
			t.Fatalf("insert %s: %v", job.name, err)
		}
	}

	queries := db.New(tx)
	// Neither a user hold nor a frame can be claimed by an export worker.
	for _, want := range []string{"short-export", "long-export"} {
		claimed, err := queries.FindAndLockPendingStitchJob(ctx, stringRef("fairness-test"))
		if err != nil {
			t.Fatalf("claim %s: %v", want, err)
		}
		if claimed.Title != want {
			t.Fatalf("claim order got %q, want %q", claimed.Title, want)
		}
	}
	if _, err := queries.FindAndLockPendingStitchJob(ctx, stringRef("fairness-test")); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("frame was claimed by the export worker: %v", err)
	}
	t.Run("bounded source repair", func(t *testing.T) {
		testExportPassageTransaction(t, ctx, tx, queries)
	})
	t.Run("only refund interrupted preflight owned by stopping encoder", func(t *testing.T) {
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		_, err := tx.Exec(ctx, `INSERT INTO stitch_jobs
			(id,created_by,created_by_agent,title,format,quality,segments,global_filters,status,attempts,stage,locked_by,render_kind)
			VALUES ($1,$2,'test','stopping','mp4','high','[]','[]','processing',4,'preparing','mine','export')`, id, owner)
		if err != nil {
			t.Fatal(err)
		}
		release := func(worker string, want int64) {
			t.Helper()
			got, err := queries.ReleaseInterruptedPreflight(ctx, &db.ReleaseInterruptedPreflightParams{ID: id, LockedBy: &worker})
			if err != nil || got != want {
				t.Fatalf("release %q: %d rows, want %d, err=%v", worker, got, want, err)
			}
		}
		release("other", 0)
		for _, stage := range []string{"render", "preparing"} {
			if _, err := tx.Exec(ctx, `UPDATE stitch_jobs SET stage=$1, hold_reason=CASE WHEN $1='preparing' THEN 'user' ELSE '' END WHERE id=$2`, stage, id); err != nil {
				t.Fatal(err)
			}
			release("mine", 0)
		}
		if _, err := tx.Exec(ctx, `UPDATE stitch_jobs SET hold_reason='', cancel_requested_at=now() WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
		release("mine", 0)
		if _, err := tx.Exec(ctx, `UPDATE stitch_jobs SET cancel_requested_at=NULL WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
		release("mine", 1)
		release("mine", 0)
		var attempts int
		if err := tx.QueryRow(ctx, `SELECT attempts FROM stitch_jobs WHERE id=$1 AND status='queued' AND locked_by IS NULL`, id).Scan(&attempts); err != nil || attempts != 3 {
			t.Fatalf("refunded attempts=%d error=%v", attempts, err)
		}
		for _, tc := range []struct {
			stage   string
			minutes int
			want    string
		}{{"preparing", 1, "processing"}, {"render", 5, "processing"}, {"preparing", 5, "queued"}} {
			if _, err := tx.Exec(ctx, `UPDATE stitch_jobs SET status='processing',stage=$2,locked_by='old',
				updated_at=now()-make_interval(mins=>$3) WHERE id=$1`, id, tc.stage, tc.minutes); err != nil {
				t.Fatal(err)
			}
			if err := queries.ResetStuckStitchJobs(ctx); err != nil {
				t.Fatal(err)
			}
			var status string
			if err := tx.QueryRow(ctx, `SELECT status,attempts FROM stitch_jobs WHERE id=$1`, id).Scan(&status, &attempts); err != nil || status != tc.want || attempts != 3 {
				t.Fatalf("after %d min %s became %s, attempts=%d error=%v", tc.minutes, tc.stage, status, attempts, err)
			}
		}
	})
}

func testExportPassageTransaction(t *testing.T, ctx context.Context, tx pgx.Tx, q *db.Queries) {
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TEMP TABLE videos (LIKE public.videos INCLUDING DEFAULTS) ON COMMIT DROP")
	exec("CREATE TEMP TABLE video_transcripts (LIKE public.video_transcripts INCLUDING DEFAULTS) ON COMMIT DROP")
	exec("CREATE TEMP TABLE ml_jobs (LIKE public.ml_jobs INCLUDING DEFAULTS) ON COMMIT DROP")
	source := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	job := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	exec("INSERT INTO videos (id,src,archived_by,title,duration_seconds,video_path) VALUES ($1,'test',gen_random_uuid(),'test',7200,'/test.mp4')", source)
	exec("INSERT INTO video_transcripts (video_id,lang,format,text,raw,cues,source,analysis_ready) VALUES ($1,'en','vtt','test','','[]','whisper',true)", source)
	exec("INSERT INTO stitch_jobs (id,created_by,created_by_agent,status,attempts,locked_by,locked_at,render_kind) VALUES ($1,gen_random_uuid(),'test','processing',1,'worker',now(),'export')", job)
	words := []FailedWord{{VideoID: source.String(), SourceTime: 123.5}}
	repair := func(owner string) pgtype.UUID {
		t.Helper()
		id, err := queueExportPassage(ctx, q, job, owner, &exportTimingError{words: words})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if repair("lost").Valid {
		t.Fatal("lost lease scheduled work")
	}
	exec("UPDATE videos SET automation_hold='{\"kinds\":[\"transcribe\"]}' WHERE id=$1", source)
	if repair("worker").Valid {
		t.Fatal("held source scheduled work")
	}
	exec("UPDATE videos SET automation_hold='{}' WHERE id=$1", source)
	dependency := repair("worker")
	if !dependency.Valid {
		t.Fatal("no dependency queued")
	}
	row, err := q.GetMLJob(ctx, dependency)
	if err != nil || !transcription.IsExportPassageRepair(row) {
		t.Fatalf("unexpected dependency: %v, %v", row, err)
	}
	if _, err := q.FindAndLockPendingStitchJob(ctx, stringRef("worker")); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("claimed while waiting: %v", err)
	}
	exec("UPDATE ml_jobs SET status='succeeded' WHERE id=$1", dependency)
	resumed, err := q.ResumeStitchExportsForJob(ctx, dependency)
	if err != nil || len(resumed) != 1 {
		t.Fatalf("resume: %v %v", resumed, err)
	}
	claim, err := q.FindAndLockPendingStitchJob(ctx, stringRef("worker"))
	if err != nil || claim.ID != job {
		t.Fatalf("reclaim: %v %v", claim, err)
	}
	if repair("worker").Valid {
		t.Fatal("repeated disputed occurrence looped")
	}
	// A subsequent preflight may report the first disputed occurrence again
	// alongside a different one. Only the new passage warrants recognition.
	words = append(words, FailedWord{VideoID: source.String(), SourceTime: 5800})
	next := repair("worker")
	if !next.Valid || next == dependency {
		t.Fatal("an old dispute blocked a different passage")
	}
	another, err := q.GetMLJob(ctx, next)
	if err != nil || another.RangeStart == nil || *another.RangeStart != 5780 {
		t.Fatalf("wrong second passage: %+v, %v", another, err)
	}
	exec("UPDATE ml_jobs SET status='succeeded' WHERE id=$1", next)
	if _, err := q.ResumeStitchExportsForJob(ctx, next); err != nil {
		t.Fatal(err)
	}
	if _, err := q.FindAndLockPendingStitchJob(ctx, stringRef("worker")); err != nil {
		t.Fatal(err)
	}
	words = words[:1]
	words[0].SourceTime = 6200
	exec("UPDATE stitch_jobs SET attempts=4 WHERE id=$1", job)
	if repair("worker").Valid {
		t.Fatal("exhausted export scheduled work")
	}
	exec("UPDATE stitch_jobs SET attempts=1,status='cancelled' WHERE id=$1", job)
	if repair("worker").Valid {
		t.Fatal("cancelled job scheduled work")
	}
	var count int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM ml_jobs").Scan(&count); err != nil || count != 2 {
		t.Fatalf("orphaned repairs: %d %v", count, err)
	}
	exec("UPDATE stitch_jobs SET status='error',attempts=4,locked_at=NULL,locked_by=NULL,last_error='censor preflight: unconfirmed source timing (1)' WHERE id=$1", job)
	if n, err := q.ResumeMeasuredPreflight(ctx, job); err != nil || n != 1 {
		t.Fatalf("recovery: n=%d err=%v", n, err)
	}
	if claim, err := q.FindAndLockPendingStitchJob(ctx, stringRef("worker")); err != nil || claim.ID != job {
		t.Fatalf("failed to use final claim: %v", err)
	}
	exec("UPDATE stitch_jobs SET status='error',locked_at=NULL,locked_by=NULL WHERE id=$1", job)
	if n, err := q.ResumeMeasuredPreflight(ctx, job); err != nil || n != 0 {
		t.Fatalf("allowed exhausted recheck: n=%d err=%v", n, err)
	}
}

func int64Ref(v int64) *int64 { return &v }

func float64Ref(v float64) *float64 { return &v }

func stringRef(v string) *string { return &v }
