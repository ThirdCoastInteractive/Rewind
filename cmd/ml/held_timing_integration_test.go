//go:build integration

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/censor"
)

// Exercise the lease fence, frozen lexicons and terminal claim path together.
func TestFinishHeldTiming(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err = dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, e := tx.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	user, video := id(), id()
	path := filepath.Join(t.TempDir(), "test.mp4")
	if err = os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXPORTS_DIR", t.TempDir())
	exec("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'test')", user, user.String())
	exec("INSERT INTO videos(id,src,archived_by,title,media,video_path,duration_seconds) VALUES($1,$2,$3,'test','file',$4,5000)", video, video.String(), user, path)
	exec(`INSERT INTO video_transcripts (video_id,lang,format,text,raw,cues,source,analysis_ready)
	VALUES ($1,'en','vtt','alpha beta','','[{"start":1000,"end":1003,"text":"alpha beta","words":[{"w":"alpha","start":1000.81,"end":1001.17,"source_measured":true},{"w":"beta","start":1001.5,"end":1001.9}]}]','whisper',true)`, video)
	alpha := censor.TimingTarget{Word: "alpha", VideoID: video.String(), SourceTime: 1000.81}
	beta := censor.TimingTarget{Word: "beta", VideoID: video.String(), SourceTime: 1001.5}
	r, ok := transcription.ExportPassage([]censor.TimingTarget{alpha, beta}, 5000)
	if !ok {
		t.Fatal("no passage")
	}
	plan, err := r.Prepare(ctx, q, video)
	if err != nil {
		t.Fatal(err)
	}
	transcription.MarkExportPassageRepair(plan)
	enqueued, err := q.EnqueueGenerationRetry(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := q.ClaimMLJobByID(ctx, &db.ClaimMLJobByIDParams{ID: enqueued.ID, WorkerID: "test", MaxAttempts: 5})
	if err != nil {
		t.Fatal(err)
	}
	hold := func(opt string, targets []censor.TimingTarget, revision int) pgtype.UUID {
		project, export := id(), id()
		exec("INSERT INTO stitch_projects(id,created_by,revision) VALUES ($1,$2,2)", project, user)
		result, _ := json.Marshal(map[string]any{"enabled": true, "status": "failed", "unconfirmed_words": targets})
		exec(`INSERT INTO stitch_jobs(id,project_id,project_revision,created_by,created_by_agent,status,attempts,stage,hold_reason,depends_on,render_options,censor_result)
		VALUES ($1,$2,$3,$4,'test','queued',2,'held','Checking disputed source words',$5,$6,$7)`, export, project, revision, user, worker.ID, opt, result)
		return export
	}
	good := hold(`{"censor":{"enabled":true,"extra":"alpha"}}`, []censor.TimingTarget{alpha}, 2)
	bad := hold(`{"censor":{"enabled":true,"extra":"alpha,beta"}}`, []censor.TimingTarget{alpha, beta}, 2)
	stale := hold(`{"censor":{"enabled":true,"extra":"alpha"}}`, []censor.TimingTarget{alpha}, 1)
	p := &db.FinishMLJobParams{ID: worker.ID, LeaseToken: id(), Status: "succeeded"}
	if n, err := finishOwnedJobWithDependents(ctx, q, worker, p); err != nil || n != 0 {
		t.Fatalf("stale lease: n=%d err=%v", n, err)
	}
	p.LeaseToken = worker.LeaseToken
	if n, err := finishOwnedJobWithDependents(ctx, q, worker, p); err != nil || n != 1 {
		t.Fatalf("finish: n=%d err=%v", n, err)
	}
	for _, export := range []pgtype.UUID{good, bad, stale} {
		var status, holdReason, message string
		var attempts int
		var detached bool
		var report []byte
		err := tx.QueryRow(ctx, `SELECT status,hold_reason,coalesce(last_error,''),attempts,depends_on IS NULL,censor_result->'timing_resolution' FROM stitch_jobs WHERE id=$1`, export).Scan(&status, &holdReason, &message, &attempts, &detached, &report)
		if err != nil || attempts != 2 || !detached {
			t.Fatalf("unexpected release: %v, %d, %v", err, attempts, detached)
		}
		switch export {
		case good:
			if status != "queued" || holdReason != "" {
				t.Fatalf("confirmed job held: %s %s", status, holdReason)
			}
		case stale:
			if holdReason == "" || status != "queued" {
				t.Fatal("stale project released")
			}
		case bad:
			var r timingReport
			if status != "error" || !strings.Contains(message, "1001.500s") || json.Unmarshal(report, &r) != nil || r.Resolved != 1 || r.Remaining != 1 {
				t.Fatalf("unresolved export: %s %s %s", status, message, report)
			}
		}
	}
	if n, err := finishOwnedJobWithDependents(ctx, q, worker, p); err != nil || n != 0 {
		t.Fatalf("consumed lease reused: n=%d err=%v", n, err)
	}
}
