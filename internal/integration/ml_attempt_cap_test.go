//go:build integration

package integration

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAnalysisMLClaimCapsTerminalizeOverCapJobsIncludingTranscription(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'attempt cap fixture','file','/fixture.mp4')", video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,priority,attempts,attempt_cap_count,last_error)
		VALUES($1,'transcribe','waiting_model',10,213,49,'runtime unavailable')`, video); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx).WithTx(tx)
	job, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "attempt-cap-test", Kinds: []string{"transcribe"}, SlotLimit: 1, MaxAttempts: 50})
	if err != nil {
		t.Fatal(err)
	}
	if job.AttemptCapCount != 50 || job.Attempts != 213 {
		t.Fatalf("waiting claim counters=(%d,%d), want cap=50 lifetime=213", job.AttemptCapCount, job.Attempts)
	}
	if err := q.FinishMLJob(ctx, &db.FinishMLJobParams{ID: job.ID, Status: "waiting_model", LastError: "runtime unavailable", LeaseToken: job.LeaseToken}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "over-cap-test", Kinds: []string{"transcribe"}, SlotLimit: 1, MaxAttempts: 50}); err == nil {
		t.Fatal("over-cap waiting job was reclaimed")
	}
	row, err := q.GetMLJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "failed" || row.LastError != "runtime unavailable; attempt cap reached before claim" {
		t.Fatalf("over-cap job status/error=(%q,%q), want failed with original error and cap reason", row.Status, row.LastError)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,priority,attempt_cap_count)
		VALUES($1,'diarize','queued',10,50)`, video); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "over-cap-claim", Kinds: []string{"diarize"}, SlotLimit: 1, MaxAttempts: 50}); err == nil {
		t.Fatal("over-cap job was claimed")
	}
	var status string
	var lastError string
	if err := tx.QueryRow(ctx, `SELECT status,last_error FROM ml_jobs WHERE video_id=$1 AND kind='diarize'`, video).Scan(&status, &lastError); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || lastError == "" {
		t.Fatalf("over-cap status/error=(%q,%q), want failed with diagnostic", status, lastError)
	}
	manualCapped := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,priority,attempt_cap_count)
		VALUES($1,'speech_tone','queued',10,50)`, video); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, "SELECT id FROM ml_jobs WHERE video_id=$1 AND kind='speech_tone'", video).Scan(&manualCapped); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ClaimMLJobByID(ctx, &db.ClaimMLJobByIDParams{ID: manualCapped, WorkerID: "over-cap-manual", MaxAttempts: 50}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("manual claim bypassed attempt cap: %v", err)
	}
	var manualStatus string
	if err := tx.QueryRow(ctx, "SELECT status FROM ml_jobs WHERE id=$1", manualCapped).Scan(&manualStatus); err != nil {
		t.Fatal(err)
	}
	if manualStatus != "failed" {
		t.Fatalf("manual over-cap status=%q want failed", manualStatus)
	}
	progressVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'progress fixture','file','/fixture-progress.mp4')", progressVideo, progressVideo.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status) VALUES($1,'transcribe','queued')`, progressVideo); err != nil {
		t.Fatal(err)
	}
	for claim := 1; claim <= 55; claim++ {
		progressJob, claimErr := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "transcript-progress", Kinds: []string{"transcribe"}, SlotLimit: 1, MaxAttempts: 50})
		if claimErr != nil {
			t.Fatalf("successful transcript checkpoint claim %d: %v", claim, claimErr)
		}
		lastError := ""
		if claim%2 == 0 {
			lastError = "yielded to an open caption or speaker model"
		}
		if finishErr := q.FinishMLJob(ctx, &db.FinishMLJobParams{ID: progressJob.ID, Status: "queued", LastError: lastError, LeaseToken: progressJob.LeaseToken}); finishErr != nil {
			t.Fatalf("finish successful checkpoint %d: %v", claim, finishErr)
		}
	}
}

func TestAnalysisMLPriorityAgingKeepsUrgentAheadAndClaimsOldBackground(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := dbc.Queries(ctx).WithTx(tx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	urgentVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	backgroundVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	mediumVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		id    pgtype.UUID
		title string
	}{{urgentVideo, "urgent"}, {backgroundVideo, "background"}, {mediumVideo, "medium"}} {
		if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,$4,'file','/fixture.mp4')", fixture.id, fixture.id.String(), user, fixture.title); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(video pgtype.UUID, priority int32, age string) pgtype.UUID {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status,priority,created_at,retry_at)
			VALUES($1,$2,'speech_tone','queued',$3,now()-$4::interval,now()-interval '1 minute')`, id, video, priority, age); err != nil {
			t.Fatal(err)
		}
		return id
	}
	urgent := insert(urgentVideo, 10, "1 minute")
	background := insert(backgroundVideo, 220, "1 hour")
	medium := insert(mediumVideo, 100, "1 minute")
	params := &db.ClaimMLJobParams{WorkerID: "priority-aging-test", Kinds: []string{"speech_tone"}, SlotLimit: 1, MaxPriority: 0, MaxAttempts: 50}
	got, err := q.ClaimMLJob(ctx, params)
	if err != nil || got.ID != urgent {
		t.Fatalf("first claim=(%+v,%v), want urgent p10 %s", got, err, urgent)
	}
	if err := q.FinishMLJob(ctx, &db.FinishMLJobParams{ID: urgent, Status: "succeeded", LeaseToken: got.LeaseToken}); err != nil {
		t.Fatal(err)
	}
	got, err = q.ClaimMLJob(ctx, params)
	if err != nil || got.ID != background {
		t.Fatalf("aged claim=(%+v,%v), want p220 background %s ahead of p100 %s", got, err, background, medium)
	}
	if got.AttemptCapCount != 1 {
		t.Fatalf("background claim cap count=%d want 1", got.AttemptCapCount)
	}
}

func TestAnalysisContextCoverageMaintenanceStopsAfterTerminalFailure(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := dbc.Queries(ctx).WithTx(tx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path,duration_seconds) VALUES($1,$2,$3,'context retry guard','file','/fixture.mp4',100)", video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,search,raw,cues,coverage)
		VALUES($1,'en','vtt','fixture speech',to_tsvector('simple','fixture speech'),'','[{"start":0,"end":100,"text":"fixture speech"}]','[[0,100]]')`, video); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := q.GetTranscriptFingerprint(ctx, video)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,transcript_hash,priority)
		VALUES($1,'context_windows','failed',$2,10)`, video, fingerprint); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		job, created, err := contextwindow.EnqueueFreshIfShort(ctx, q, video)
		if err != nil || created || job != nil {
			t.Fatalf("maintenance attempt %d job=%+v created=%v err=%v; terminal failure should suppress retry", attempt, job, created, err)
		}
	}
	var jobs int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM ml_jobs WHERE video_id=$1 AND kind='context_windows'`, video).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 1 {
		t.Fatalf("maintenance created %d context jobs after terminal failure; want only the failed row", jobs)
	}
}
