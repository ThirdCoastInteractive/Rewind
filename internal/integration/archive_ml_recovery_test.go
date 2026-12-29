//go:build integration

package integration

import (
	"testing"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/internal/db"
)

func TestAnalysisArchiveMLRecoveryUsesCurrentWorkOnce(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	user := uuid.New()
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String())
	video := func(media, hold string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		exec(`INSERT INTO videos(id,src,archived_by,title,media,video_path,duration_seconds,automation_hold)
			VALUES($1,$2,$3,'fixture',$4,'/downloads/fixture.mp4',600,$5::jsonb)`, id, id.String(), user, media, hold)
		return id
	}
	job := func(videoID uuid.UUID, kind, status, message string, minutesAgo int) uuid.UUID {
		t.Helper()
		id := uuid.New()
		exec(`INSERT INTO ml_jobs(id,video_id,kind,status,last_error,attempts,attempt_cap_count,checkpoint,updated_at,prompt_version)
			VALUES($1,$2,$3,$4,$5,12,12,'{"chunk":14}',now()-make_interval(mins=>$6),$7)`,
			id, videoID, kind, status, message, minutesAgo, id.String())
		return id
	}
	bad := `judgment "hook" has no numeric score: missing number`
	current := job(video("file", "{}"), "context_windows", "failed", bad, 10)
	second := job(video("file", "{}"), "context_windows", "failed", bad, 11)
	held := job(video("file", `{"kinds":["context_windows"]}`), "context_windows", "failed", bad, 2)
	metadata := job(video("metadata", "{}"), "context_windows", "failed", bad, 2)
	stoppedVideo := video("file", "{}")
	stale := job(stoppedVideo, "context_windows", "failed", bad, 12)
	job(stoppedVideo, "context_windows", "cancelled", "", 1)
	alreadyScoredVideo := video("file", "{}")
	historical := job(alreadyScoredVideo, "context_windows", "failed", bad, 9)
	job(alreadyScoredVideo, "context_windows", "succeeded", "", 1)
	unrecognized := job(video("file", "{}"), "context_windows", "failed", "manual context edit could not be reconciled", 5)
	faceVideo := video("file", "{}")
	face := job(faceVideo, "face_index", "failed", `Get "/v1/capabilities": connect: connection refused`, 10)
	exec("INSERT INTO face_index_selections(video_id,enabled) VALUES($1,true)", faceVideo)
	exec(`INSERT INTO ml_runtime_health(kind,last_error,verified_at,retry_at) VALUES
		('ollama','',now(),now()),('vision','offline',now()-interval '1 hour',now()+interval '1 hour')`)

	params := &db.RecoverFailedArchiveMLJobsParams{Kinds: []string{"context_windows", "face_index"}, LimitPerKind: 1}
	recover := func(want ...uuid.UUID) {
		t.Helper()
		rows, err := q.RecoverFailedArchiveMLJobs(ctx, params)
		if err != nil || len(rows) != len(want) {
			t.Fatalf("recovered %v, error %v, want %v", rows, err, want)
		}
		got := map[uuid.UUID]bool{}
		for _, row := range rows {
			got[uuid.UUID(row.ID.Bytes)] = true
		}
		for _, id := range want {
			if !got[id] {
				t.Fatalf("expected recovery of %s, got %v", id, got)
			}
		}
	}
	recover(current)
	recover()
	var checkpoint, status string
	var attempts, cap int
	if err := dbc.Pool.QueryRow(ctx, `SELECT status,checkpoint->>'chunk',attempts,attempt_cap_count FROM ml_jobs WHERE id=$1`, current).Scan(&status, &checkpoint, &attempts, &cap); err != nil {
		t.Fatal(err)
	}
	if status != "queued" || checkpoint != "14" || attempts != 12 || cap != 0 {
		t.Fatalf("recovered job = %s, checkpoint %s, attempts %d, cap %d", status, checkpoint, attempts, cap)
	}
	exec("UPDATE ml_jobs SET status='failed',last_error=$2 WHERE id=$1", current, bad)
	exec("UPDATE ml_runtime_health SET last_error='',verified_at=now(),retry_at=now() WHERE kind='vision'")
	recover(second, face)
	exec("UPDATE ml_jobs SET status='failed',last_error=$2 WHERE id=$1", second, bad)
	recover()
	for _, id := range []uuid.UUID{held, metadata, stale, historical, unrecognized} {
		var n int
		if err := dbc.Pool.QueryRow(ctx, "SELECT count(*) FROM ml_job_recoveries WHERE job_id=$1", id).Scan(&n); err != nil || n != 0 {
			t.Fatalf("ineligible job %s recovered %d times, error %v", id, n, err)
		}
	}
}
