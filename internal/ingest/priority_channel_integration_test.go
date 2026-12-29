//go:build integration

package ingest

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const priorityChannelTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func TestBackgroundTranscribeUsesPriorityChannelFallback(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: priorityChannelTestDSN, DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	dbc := &db.DatabaseConnection{Pool: pool}
	defer dbc.Close()
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	userID, creatorID, channelID, videoID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := tx.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, userID, userID.String(), userID.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,'priority channel fixture')`, creatorID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,creator_id) VALUES($1,'integration',$2,$3)`, channelID, channelID.String(), creatorID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,channel_row_id,show_creator_id) VALUES($1,$2,$3,'priority channel fixture',$4,NULL)`, videoID, videoID.String(), userID, channelID); err != nil {
		t.Fatal(err)
	}

	ctx = runtimecfg.WithSnapshot(ctx, runtimecfg.Snapshot{"ml.priority_shows": creatorID.String()})
	videoUUID := pgtype.UUID{Bytes: [16]byte(videoID), Valid: true}
	queued := &priorityCapture{}
	plugin.Reset()
	plugin.Use(plugin.Set{ML: queued})
	defer plugin.Reset()
	if err := enqueueTranscribeJob(ctx, db.New(dbc.Pool).WithTx(tx), videoUUID); err != nil {
		t.Fatal(err)
	}
	if queued.job.Priority != LiveTranscribePriority || queued.job.PromptVersion != "" {
		t.Fatalf("channel-owned priority show enqueued priority=%d prompt=%q; want %d and empty prompt", queued.job.Priority, queued.job.PromptVersion, LiveTranscribePriority)
	}
}

type priorityCapture struct{ job plugin.Job }

func (c *priorityCapture) Enqueue(_ context.Context, job plugin.Job) (string, error) {
	c.job = job
	return "priority-capture", nil
}
