//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

// Run against make integration-up. A lock at job startup holds each real
// handler in flight so the number and identity of concurrent claims are observable.
func TestMLWorkerProcessesDifferentVideosInParallel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	admin, err := pgx.Connect(ctx, "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	name := "worker_test_" + uuid.NewString()
	ident := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+ident); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP DATABASE "+ident); err != nil {
			t.Error(err)
		}
	}()
	config, err := pgxpool.ParseConfig(admin.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `WITH u AS (
		INSERT INTO users(id,user_name,email,password,enabled) VALUES (gen_random_uuid(),'parallel','parallel@test','fixture',true) RETURNING id
	), v AS (
		INSERT INTO videos(id,src,title,archived_by) SELECT gen_random_uuid(),n::text,'parallel test',u.id FROM u,generate_series(1,3) n RETURNING id,src
	)
	INSERT INTO ml_jobs(video_id,kind,priority,input_hash)
	SELECT v.id,'comment_classify',v.src::integer * 10 + n,n::text FROM v,generate_series(1,2) n`)
	if err != nil {
		t.Fatal(err)
	}
	gate, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback(context.Background())
	if _, err := gate.Exec(ctx, "LOCK TABLE job_configuration IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	workerCtx, stop := context.WithCancel(runtimecfg.WithSnapshot(ctx, runtimecfg.Snapshot{"ml.concurrent": 2}))
	done := make(chan struct{})
	go func() {
		defer close(done)
		mlWorker(workerCtx, dbc, "parallel-test", "", &mlcore.Ollama{}, nil, []string{"comment_classify"})
	}()
	defer func() { stop(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var active, videos, queued int
		err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='processing'),
			count(DISTINCT video_id) FILTER (WHERE status='processing'),
			count(*) FILTER (WHERE status='queued') FROM ml_jobs WHERE kind='comment_classify'`).Scan(&active, &videos, &queued)
		if err != nil {
			t.Fatal(err)
		}
		if active == 2 && videos == 2 && queued == 4 {
			return
		}
		if time.Now().After(deadline) || active > 2 || active != videos {
			t.Fatalf("%d active jobs on %d videos and %d queued, want 2, 2, 4", active, videos, queued)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
