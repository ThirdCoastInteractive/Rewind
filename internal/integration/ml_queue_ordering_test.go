//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

const mlQueueTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func TestClaimMLJobPrefersStartedTranscription(t *testing.T) {
	ctx := context.Background()
	dbc, err := openMLQueueDB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dbc.Close()
	tx, err := dbc.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(dbc).WithTx(tx)
	user := insertQueueTestUser(t, ctx, tx)
	long := insertQueueTestVideo(t, ctx, tx, user, 8*60*60)
	short := insertQueueTestVideo(t, ctx, tx, user, 20*60)
	started := insertQueueTestJob(t, ctx, tx, long, "transcribe", 160, `{"slice_end":300}`)
	insertQueueTestJob(t, ctx, tx, short, "transcribe", 160, `{}`)
	got, err := q.ClaimMLJob(ctx, &db.ClaimMLJobParams{WorkerID: "queue-order-test", Kinds: []string{"transcribe"}, SlotLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != started {
		t.Fatalf("claimed %s, want started long job %s", got.ID, started)
	}
}

func TestActiveAudioDedupeMigration(t *testing.T) {
	ctx := context.Background()
	p := openMLDedupeSchema(t, ctx)
	defer p.Close()
	q := db.New(p)
	video := uuid.New()
	keep := uuid.New()
	duplicate := uuid.New()
	if _, err := p.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status,created_at) VALUES
        ($1,$3,'diarize','queued',now()-interval '2 minutes'),
        ($2,$3,'diarize','queued',now()-interval '1 minute')`, keep, duplicate, video); err != nil {
		t.Fatal(err)
	}
	processingKeep := uuid.New()
	processingDuplicate := uuid.New()
	video2 := uuid.New()
	if _, err := p.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status) VALUES
        ($1,$3,'audio_events','processing'), ($2,$3,'audio_events','queued')`, processingKeep, processingDuplicate, video2); err != nil {
		t.Fatal(err)
	}
	applyMLDedupeMigration(t, ctx, p)
	for id, status := range map[uuid.UUID]string{keep: "queued", duplicate: "superseded", processingKeep: "processing", processingDuplicate: "superseded"} {
		var got string
		if err := p.QueryRow(ctx, `SELECT status FROM ml_jobs WHERE id=$1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != status {
			t.Errorf("job %s status=%q want %q", id, got, status)
		}
	}
	if _, err := p.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status) VALUES($1,$2,'diarize','queued')`, uuid.New(), video); err == nil {
		t.Fatal("partial unique index accepted a second active diarize job")
	}

	videoUUID := pgtype.UUID{Bytes: [16]byte(video), Valid: true}
	base := &db.EnqueueMLJobParams{VideoID: videoUUID, Kind: "audio_events", Priority: 450, ModelDigest: "sidecar-up", PromptVersion: "audio-v1", InputHash: "same-media"}
	if err := q.EnqueueMLJob(ctx, base); err != nil {
		t.Fatal(err)
	}
	changedDigest := *base
	changedDigest.ModelDigest = "sidecar-down-fallback"
	if err := q.EnqueueMLJob(ctx, &changedDigest); err != nil {
		t.Fatalf("duplicate enqueue should be benign: %v", err)
	}
	terminal := uuid.New()
	if _, err := p.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status,priority,model_digest,prompt_version,input_hash) VALUES($1,$2,'audio_events','failed',450,'terminal-digest','audio-v1','other-media')`, terminal, video); err != nil {
		t.Fatal(err)
	}
	requeue := &db.RequeueMLJobParams{VideoID: videoUUID, Kind: "audio_events", ModelDigest: "terminal-digest", PromptVersion: "audio-v1", InputHash: "other-media"}
	if err := q.RequeueMLJob(ctx, requeue); err != nil {
		t.Fatalf("requeue blocked by another active job should be benign: %v", err)
	}
	rows, err := q.RetryMLJob(ctx, pgtype.UUID{Bytes: [16]byte(terminal), Valid: true})
	if err != nil || rows != 0 {
		t.Fatalf("retry with an active peer rows=%d err=%v", rows, err)
	}
	var terminalStatus string
	if err := p.QueryRow(ctx, `SELECT status FROM ml_jobs WHERE id=$1`, terminal).Scan(&terminalStatus); err != nil {
		t.Fatal(err)
	}
	if terminalStatus != "failed" {
		t.Fatalf("terminal row changed to %q", terminalStatus)
	}
	if _, err := p.Exec(ctx, `UPDATE ml_jobs SET status='succeeded' WHERE video_id=$1 AND kind='audio_events' AND status='queued'`, video); err != nil {
		t.Fatal(err)
	}
	if err := q.RequeueMLJob(ctx, requeue); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, `UPDATE ml_jobs SET status='failed' WHERE id=$1`, terminal); err != nil {
		t.Fatal(err)
	}
	rows, err = q.RetryMLJob(ctx, pgtype.UUID{Bytes: [16]byte(terminal), Valid: true})
	if err != nil || rows != 1 {
		t.Fatalf("retry without active peer rows=%d err=%v", rows, err)
	}
	if err := testConcurrentEnqueueAndRequeue(ctx, p, q, videoUUID, requeue); err != nil {
		t.Fatal(err)
	}
}

func TestActiveAudioDedupeMigrationRefusesDuplicateWorkers(t *testing.T) {
	ctx := context.Background()
	p := openMLDedupeSchema(t, ctx)
	defer p.Close()
	video, a, b := uuid.New(), uuid.New(), uuid.New()
	if _, err := p.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status) VALUES($1,$3,'diarize','processing'),($2,$3,'diarize','processing')`, a, b, video); err != nil {
		t.Fatal(err)
	}
	if err := applyMLDedupeMigrationErr(ctx, p); err == nil {
		t.Fatal("migration should refuse ambiguous duplicate processing jobs")
	}
	var count int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM ml_jobs WHERE video_id=$1 AND status='processing'`, video).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("guard changed processing rows: count=%d", count)
	}
}

func openMLDedupeSchema(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	admin, err := pgxpool.New(ctx, mlQueueTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	schema := "mlqueue_" + uuid.NewString()[:8]
	if _, err := admin.Exec(ctx, `CREATE SCHEMA `+pgx.Identifier{schema}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `DROP SCHEMA `+pgx.Identifier{schema}.Sanitize()+` CASCADE`)
	})
	connConfig, err := pgxpool.ParseConfig(mlQueueTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	connConfig.ConnConfig.RuntimeParams["search_path"] = schema
	p, err := pgxpool.NewWithConfig(ctx, connConfig)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Exec(ctx, `CREATE TABLE ml_jobs (
        id uuid PRIMARY KEY DEFAULT gen_random_uuid(), video_id uuid NOT NULL, kind text NOT NULL, status text NOT NULL,
        priority integer NOT NULL DEFAULT 160, transcript_hash text NOT NULL DEFAULT '', model_digest text NOT NULL DEFAULT '',
        prompt_version text NOT NULL DEFAULT '', input_hash text NOT NULL DEFAULT '', failure_count integer NOT NULL DEFAULT 0,
        retry_at timestamptz NOT NULL DEFAULT now(), checkpoint jsonb NOT NULL DEFAULT '{}', attempts integer NOT NULL DEFAULT 0,
        created_at timestamptz NOT NULL DEFAULT now(), last_error text NOT NULL DEFAULT '',
        locked_at timestamptz, locked_by text NOT NULL DEFAULT '', lease_token uuid, updated_at timestamptz NOT NULL DEFAULT now()
    )`)
	if err != nil {
		p.Close()
		t.Fatal(err)
	}
	return p
}

func testConcurrentEnqueueAndRequeue(ctx context.Context, p *pgxpool.Pool, q *db.Queries, video pgtype.UUID, requeue *db.RequeueMLJobParams) error {
	const workers = 8
	if _, err := p.Exec(ctx, `UPDATE ml_jobs SET status='failed' WHERE video_id=$1 AND kind='audio_events' AND status='queued'`, video); err != nil {
		return err
	}
	results := make(chan error, workers*2)
	for i := 0; i < workers; i++ {
		go func(i int) {
			params := &db.EnqueueMLJobParams{VideoID: video, Kind: "audio_events", Priority: 450, ModelDigest: fmt.Sprintf("digest-%d", i), PromptVersion: "audio-v1", InputHash: fmt.Sprintf("media-%d", i)}
			results <- q.EnqueueMLJob(ctx, params)
		}(i)
		go func() { results <- q.RequeueMLJob(ctx, requeue) }()
	}
	for i := 0; i < workers*2; i++ {
		if err := <-results; err != nil {
			return err
		}
	}
	var active int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM ml_jobs WHERE video_id=$1 AND kind='audio_events' AND status IN ('queued','processing','retry_wait','waiting_model','waiting_assets')`, video).Scan(&active); err != nil {
		return err
	}
	if active != 1 {
		return fmt.Errorf("concurrent enqueue/requeue left %d active jobs, want 1", active)
	}
	return nil
}

func applyMLDedupeMigration(t *testing.T, ctx context.Context, p *pgxpool.Pool) {
	t.Helper()
	if err := applyMLDedupeMigrationErr(ctx, p); err != nil {
		t.Fatal(err)
	}
}

func applyMLDedupeMigrationErr(ctx context.Context, p *pgxpool.Pool) error {
	_, source, _, _ := runtime.Caller(0)
	migrationPath := filepath.Join(filepath.Dir(source), "..", "db", "sql", "migrations", "00140_active_audio_job_dedupe.sql")
	migration, err := os.ReadFile(migrationPath)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "ml-dedupe-migration-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "00140_active_audio_job_dedupe.sql"), migration, 0o600); err != nil {
		return err
	}
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	std := stdlib.OpenDBFromPool(p)
	defer std.Close()
	goose.SetBaseFS(os.DirFS(dir))
	defer goose.SetBaseFS(nil)
	return goose.UpToContext(ctx, std, ".", 140)
}

func openMLQueueDB(ctx context.Context) (*db.DatabaseConnection, error) {
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: mlQueueTestDSN, DatabaseRetries: 1})
	if err != nil {
		return nil, err
	}
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		dbc.Close()
		return nil, err
	}
	return dbc, nil
}

func insertQueueTestUser(t *testing.T, ctx context.Context, tx pgx.Tx) pgtype.UUID {
	t.Helper()
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, id, id.String(), id.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertQueueTestVideo(t *testing.T, ctx context.Context, tx pgx.Tx, user pgtype.UUID, duration int32) pgtype.UUID {
	t.Helper()
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,duration_seconds) VALUES($1,$2,$3,'queue fixture',$4)`, id, id.String(), user, duration); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertQueueTestJob(t *testing.T, ctx context.Context, tx pgx.Tx, video pgtype.UUID, kind string, priority int32, checkpoint string) pgtype.UUID {
	t.Helper()
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	var data json.RawMessage = []byte(checkpoint)
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status,priority,checkpoint,retry_at) VALUES($1,$2,$3,'queued',$4,$5,now()-interval '1 minute')`, id, video, kind, priority, data); err != nil {
		t.Fatal(err)
	}
	return id
}
