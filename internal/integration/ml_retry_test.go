//go:build integration

package integration

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/db"
	dblanguage "thirdcoast.systems/rewind/pkg/utils/language"
)

func TestAnalysisMLAutomaticEnqueuePreservesOperatorStates(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	tx, err := pool.Begin(ctx)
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
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path,created_at) VALUES($1,$2,$3,'retry fixture','file','/fixture.mp4',now()-interval '1 year')", video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertVideoTranscript(ctx, &db.UpsertVideoTranscriptParams{
		VideoID: video, Lang: dblanguage.Tag(language.English), Format: "vtt", Text: "Fixture speech.", Raw: "WEBVTT\n", Cues: []byte(`[{"start":0,"end":2,"text":"Fixture speech."}]`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO clips(video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,0,2,2,$2,'recent demand')", video, user); err != nil {
		t.Fatal(err)
	}
	guidedVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path,created_at) VALUES($1,$2,$3,'guided fixture','file','/fixture.mp4',now()-interval '1 year')", guidedVideo, guidedVideo.String(), user); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertVideoTranscript(ctx, &db.UpsertVideoTranscriptParams{
		VideoID: guidedVideo, Lang: dblanguage.Tag(language.English), Format: "vtt", Text: "Guided fixture speech.", Raw: "WEBVTT\n", Cues: []byte(`[{"start":0,"end":2,"text":"Guided fixture speech."}]`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO clips(video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,0,2,2,$2,'recent guided demand')", guidedVideo, user); err != nil {
		t.Fatal(err)
	}
	guidedHash, err := q.GetTranscriptFingerprint(ctx, guidedVideo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO context_window_sets(video_id,transcript_hash,model_digest,prompt_version,status) VALUES($1,$2,'','context-v6-timeline:retry:'||$3,'succeeded')", guidedVideo, guidedHash, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := q.GetTranscriptFingerprint(ctx, video)
	if err != nil {
		t.Fatal(err)
	}
	params := &db.EnqueueDemandContextJobsParams{ModelDigest: "", PromptVersion: "context-v6-timeline", IncludeRecentFiles: true}
	if err := q.EnqueueDemandContextJobs(ctx, params); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO runtime_settings(key,value) VALUES('ml.paused','true'::jsonb) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "pause-regression", Kinds: []string{"context_windows"}, SlotLimit: 1}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("database pause gate allowed a claim: %v", err)
	}
	if _, err := tx.Exec(ctx, "UPDATE runtime_settings SET value='false'::jsonb WHERE key='ml.paused'"); err != nil {
		t.Fatal(err)
	}
	var guidedJobs int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM ml_jobs WHERE video_id=$1 AND kind='context_windows'", guidedVideo).Scan(&guidedJobs); err != nil || guidedJobs != 0 {
		t.Fatalf("successful guided output should suppress routine base prompt enqueue: jobs=%d err=%v", guidedJobs, err)
	}
	var inputHash string
	if err := tx.QueryRow(ctx, "SELECT input_hash FROM ml_jobs WHERE video_id=$1 AND kind='context_windows'", video).Scan(&inputHash); err != nil {
		t.Fatal(err)
	}
	requeue := &db.RequeueMLJobParams{VideoID: video, Kind: "context_windows", TranscriptHash: fingerprint, InputHash: inputHash, ModelDigest: "", PromptVersion: params.PromptVersion}
	for _, status := range []string{"paused", "cancelled", "failed", "succeeded", "retry_wait", "waiting_model", "waiting_assets"} {
		if _, err := tx.Exec(ctx, "UPDATE ml_jobs SET status=$2,failure_count=3,retry_at=now()+interval '1 hour',last_error='operator state' WHERE video_id=$1 AND kind='context_windows'", video, status); err != nil {
			t.Fatal(err)
		}
		if err := q.EnqueueDemandContextJobs(ctx, params); err != nil {
			t.Fatal(err)
		}
		if err := q.PromoteContextJobs(ctx, &db.PromoteContextJobsParams{VideoID: video, TranscriptHash: fingerprint}); err != nil {
			t.Fatal(err)
		}
		if err := q.SupersedeStaleContextJobs(ctx, &db.SupersedeStaleContextJobsParams{VideoID: video, TranscriptHash: fingerprint, InputHash: inputHash}); err != nil {
			t.Fatal(err)
		}
		var got string
		var failures int32
		var lastErr string
		var retryAt pgtype.Timestamptz
		if err := tx.QueryRow(ctx, "SELECT status,failure_count,last_error,retry_at FROM ml_jobs WHERE video_id=$1 AND kind='context_windows'", video).Scan(&got, &failures, &lastErr, &retryAt); err != nil {
			t.Fatal(err)
		}
		if got != status || failures != 3 || lastErr != "operator state" || !retryAt.Valid || !retryAt.Time.After(time.Now()) {
			t.Fatalf("maintenance enqueue changed %s row: status=%s failures=%d error=%q retry_at=%v", status, got, failures, lastErr, retryAt)
		}
		if err := q.RequeueMLJob(ctx, requeue); err != nil {
			t.Fatalf("explicit regeneration of %s row: %v", status, err)
		}
		if err := tx.QueryRow(ctx, "SELECT status,failure_count,last_error FROM ml_jobs WHERE video_id=$1 AND kind='context_windows'", video).Scan(&got, &failures, &lastErr); err != nil {
			t.Fatal(err)
		}
		if got != "queued" || failures != 0 || lastErr != "" {
			t.Fatalf("explicit regeneration did not reset %s row: status=%s failures=%d error=%q", status, got, failures, lastErr)
		}
	}
	for _, status := range []string{"paused", "cancelled"} {
		if _, err := tx.Exec(ctx, "UPDATE ml_jobs SET status=$2,failure_count=3,retry_at=now()+interval '1 hour',last_error='operator state' WHERE video_id=$1 AND kind='context_windows'", video, status); err != nil {
			t.Fatal(err)
		}
		if err := q.SupersedeStaleContextJobs(ctx, &db.SupersedeStaleContextJobsParams{VideoID: video, TranscriptHash: "new-transcript", InputHash: "new-evidence"}); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := tx.QueryRow(ctx, "SELECT status FROM ml_jobs WHERE video_id=$1 AND kind='context_windows'", video).Scan(&got); err != nil || got != status {
			t.Fatalf("stale supersede overwrote operator %s state: status=%s err=%v", status, got, err)
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE ml_jobs SET status='processing',locked_at=now(),locked_by='fixture',lease_token=gen_random_uuid() WHERE video_id=$1 AND kind='context_windows'", video); err != nil {
		t.Fatal(err)
	}
	if n, err := q.PauseMLJobs(ctx); err != nil || n != 1 {
		t.Fatalf("global pause should fence one in-flight job: rows=%d err=%v", n, err)
	}
	var statusNow string
	var lockedAt pgtype.Timestamptz
	var leaseToken pgtype.UUID
	if err := tx.QueryRow(ctx, "SELECT status,locked_at,lease_token FROM ml_jobs WHERE video_id=$1 AND kind='context_windows'", video).Scan(&statusNow, &lockedAt, &leaseToken); err != nil {
		t.Fatal(err)
	}
	if statusNow != "queued" || lockedAt.Valid || leaseToken.Valid {
		t.Fatalf("global pause did not release the current lease: status=%s locked=%v token=%v", statusNow, lockedAt.Valid, leaseToken.Valid)
	}
}

func TestAnalysisHasContextDemandUsesActiveOrRecentEvidence(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	tx, err := pool.Begin(ctx)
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
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path,created_at) VALUES($1,$2,$3,'demand fixture','file','/fixture.mp4',now()-interval '1 year')", video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO context_window_sets(video_id,transcript_hash,model_digest,prompt_version,status) VALUES($1,'old','model','context-v6-timeline','succeeded')", video); err != nil {
		t.Fatal(err)
	}
	if demand, err := q.HasContextDemand(ctx, video); err != nil || demand {
		t.Fatalf("terminal context set alone should not create demand: demand=%v err=%v", demand, err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO ml_jobs(video_id,kind,status,transcript_hash) VALUES($1,'context_windows','processing','active')", video); err != nil {
		t.Fatal(err)
	}
	if demand, err := q.HasContextDemand(ctx, video); err != nil || !demand {
		t.Fatalf("active context job should create demand: demand=%v err=%v", demand, err)
	}
	if _, err := tx.Exec(ctx, "UPDATE ml_jobs SET status='paused' WHERE video_id=$1 AND kind='context_windows'", video); err != nil {
		t.Fatal(err)
	}
	if demand, err := q.HasContextDemand(ctx, video); err != nil || demand {
		t.Fatalf("paused context job should not create demand: demand=%v err=%v", demand, err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO clips(video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,0,2,2,$2,'recent demand')", video, user); err != nil {
		t.Fatal(err)
	}
	if demand, err := q.HasContextDemand(ctx, video); err != nil || !demand {
		t.Fatalf("recent clip should create demand: demand=%v err=%v", demand, err)
	}
	if _, err := tx.Exec(ctx, "UPDATE clips SET updated_at=now()-interval '25 hours' WHERE video_id=$1", video); err != nil {
		t.Fatal(err)
	}
	if demand, err := q.HasContextDemand(ctx, video); err != nil || demand {
		t.Fatalf("old clip should not create demand: demand=%v err=%v", demand, err)
	}
}

func TestAnalysisHigherPriorityMLJobsAreScopedToWorkerKinds(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	tx, err := pool.Begin(ctx)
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
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'priority fixture','file','/fixture.mp4')", video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if err := q.EnqueueMLJob(ctx, &db.EnqueueMLJobParams{VideoID: video, Kind: "comment_classify", Priority: 100, TranscriptHash: "cpu"}); err != nil {
		t.Fatal(err)
	}
	params := &db.HasHigherPriorityMLJobParams{Priority: 500, Kinds: []string{"visual_index", "transcribe", "context_windows"}}
	if higher, err := q.HasHigherPriorityMLJob(ctx, params); err != nil || higher {
		t.Fatalf("unrelated CPU classifier job should not make GPU work yield: higher=%v err=%v", higher, err)
	}
	params.Kinds = []string{"comment_classify"}
	if higher, err := q.HasHigherPriorityMLJob(ctx, params); err != nil || !higher {
		t.Fatalf("runnable job in the same worker group should trigger yield: higher=%v err=%v", higher, err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO ml_runtime_health(kind,retry_at) VALUES('comment_classify',now()+interval '15 minutes')"); err != nil {
		t.Fatal(err)
	}
	if higher, err := q.HasHigherPriorityMLJob(ctx, params); err != nil || higher {
		t.Fatalf("cooled-down work should not trigger yield: higher=%v err=%v", higher, err)
	}
}

func TestAnalysisEmptyInputHashDoesNotSupersedeCurrentContext(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	tx, err := pool.Begin(ctx)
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
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path,created_at) VALUES($1,$2,$3,'input hash fixture','file','/fixture.mp4',now()-interval '1 year')", video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertVideoTranscript(ctx, &db.UpsertVideoTranscriptParams{
		VideoID: video, Lang: dblanguage.Tag(language.English), Format: "vtt", Text: "Fixture speech.", Raw: "WEBVTT\n", Cues: []byte(`[{"start":0,"end":2,"text":"Fixture speech."}]`),
	}); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := q.GetTranscriptFingerprint(ctx, video)
	if err != nil {
		t.Fatal(err)
	}
	const enriched = "enriched-evidence"
	if _, err := tx.Exec(ctx, "INSERT INTO ml_jobs(video_id,kind,status,transcript_hash,input_hash,last_error) VALUES($1,'context_windows','queued',$2,$3,'keep me')", video, fingerprint, enriched); err != nil {
		t.Fatal(err)
	}
	if err := q.SupersedeStaleContextJobs(ctx, &db.SupersedeStaleContextJobsParams{VideoID: video, TranscriptHash: fingerprint, InputHash: ""}); err != nil {
		t.Fatal(err)
	}
	var status, inputHash, lastErr string
	if err := tx.QueryRow(ctx, "SELECT status,input_hash,last_error FROM ml_jobs WHERE video_id=$1 AND kind='context_windows'", video).Scan(&status, &inputHash, &lastErr); err != nil {
		t.Fatal(err)
	}
	if status != "queued" || inputHash != enriched || lastErr != "keep me" {
		t.Fatalf("empty input hash superseded current enriched job: status=%s input_hash=%q last_error=%q", status, inputHash, lastErr)
	}
	if err := q.SupersedeStaleContextJobs(ctx, &db.SupersedeStaleContextJobsParams{VideoID: video, TranscriptHash: fingerprint, InputHash: "other-evidence"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, "SELECT status,input_hash,last_error FROM ml_jobs WHERE video_id=$1 AND kind='context_windows'", video).Scan(&status, &inputHash, &lastErr); err != nil {
		t.Fatal(err)
	}
	if status != "superseded" || inputHash != enriched {
		t.Fatalf("input hash mismatch should supersede claimable context job: status=%s input_hash=%q last_error=%q", status, inputHash, lastErr)
	}
}

func TestAnalysisClaimMLJobHonorsMaxPriority(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	pool := dbc.Pool
	tx, err := pool.Begin(ctx)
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
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'priority cap fixture','file','/fixture.mp4')", video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	seedContextClaimPrerequisites(t, ctx, tx, video)
	sweep := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	fresh := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO ml_jobs(id,video_id,kind,status,priority,retry_at) VALUES($1,$2,'speech_tone','queued',450,now()-interval '1 minute')", sweep, video); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO ml_jobs(id,video_id,kind,status,priority,retry_at) VALUES($1,$2,'context_windows','queued',40,now()-interval '1 minute')", fresh, video); err != nil {
		t.Fatal(err)
	}
	job, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "max-priority", Kinds: []string{"context_windows", "speech_tone"}, SlotLimit: 1, MaxPriority: 200})
	if err != nil {
		t.Fatal(err)
	}
	if job.ID != fresh || job.Priority != 40 {
		t.Fatalf("max priority claim returned priority %d job %v, want priority 40 job %v", job.Priority, job.ID, fresh)
	}
	var sweepStatus string
	if err := tx.QueryRow(ctx, "SELECT status FROM ml_jobs WHERE id=$1", sweep).Scan(&sweepStatus); err != nil || sweepStatus != "queued" {
		t.Fatalf("priority 450 job should stay queued: status=%s err=%v", sweepStatus, err)
	}
}
