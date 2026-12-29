//go:build integration

package main

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

func TestRequireMLJobSucceededReadsPersistedStatus(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := dbc.Queries(ctx).WithTx(tx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	job := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title,media,video_path) VALUES($1,$2,$3,'finish fixture','file','/fixture.mp4')", video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO ml_jobs(id,video_id,kind,status) VALUES($1,$2,'context_windows','processing')", job, video); err != nil {
		t.Fatal(err)
	}
	if err := requireMLJobSucceeded(ctx, q, job); err == nil {
		t.Fatal("processing row was reported as successfully finished")
	}
	if _, err := tx.Exec(ctx, "UPDATE ml_jobs SET status='succeeded' WHERE id=$1", job); err != nil {
		t.Fatal(err)
	}
	if err := requireMLJobSucceeded(ctx, q, job); err != nil {
		t.Fatalf("persisted succeeded row was rejected: %v", err)
	}
}
