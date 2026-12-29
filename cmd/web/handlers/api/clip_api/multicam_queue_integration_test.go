//go:build integration

package clip_api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestMulticamCensorOptionsStayInvisibleUntilCommit(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{
		DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	user := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", user, user.String()); err != nil {
		t.Fatal(err)
	}
	id, err := insertMulticamJob(ctx, tx, &db.CreateStitchJobParams{
		CreatedBy: user, Title: "atomic multicam fixture", Format: "mp4", Quality: "high", Segments: []byte("[]"), GlobalFilters: []byte("[]"),
	}, censor.Options{Enabled: true, Mode: "silence"})
	if err != nil {
		t.Fatal(err)
	}
	var options []byte
	if err := tx.QueryRow(ctx, "SELECT render_options FROM stitch_jobs WHERE id=$1", id).Scan(&options); err != nil {
		t.Fatal(err)
	}
	var stored stitch.RenderOptions
	if err := json.Unmarshal(options, &stored); err != nil || stored.Censor == nil || !stored.Censor.Enabled {
		t.Fatalf("queued job lost censor options: %s (%v)", options, err)
	}
	var visible bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM stitch_jobs WHERE id=$1)", id).Scan(&visible); err != nil {
		t.Fatal(err)
	}
	if visible {
		t.Fatal("polling encoder could see job before options committed")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM stitch_jobs WHERE id=$1)", id).Scan(&visible); err != nil || visible {
		t.Fatalf("rolled-back queue left a runnable job: visible=%v err=%v", visible, err)
	}
}
