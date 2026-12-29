//go:build integration

package mcp

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

func TestChannelVideoCountsIncludeMetadataAndScopeByChannel(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `CREATE TEMP TABLE videos(channel_row_id uuid, uploader text, media text, video_path text, deleted_at timestamptz);
		CREATE TEMP TABLE channels(id uuid, deleted_at timestamptz)`); err != nil {
		t.Fatal(err)
	}
	channelA, channelB := uuid.New(), uuid.New()
	for _, row := range []struct {
		channel pgtype.UUID
		media   string
		path    string
	}{
		{pgtype.UUID{Bytes: channelA, Valid: true}, "metadata", ""},
		{pgtype.UUID{Bytes: channelA, Valid: true}, "file", "/a/video.mp4"},
		{pgtype.UUID{Bytes: channelB, Valid: true}, "file", "/b/video.mp4"},
	} {
		if _, err = tx.Exec(ctx, "INSERT INTO videos(channel_row_id,uploader,media,video_path) VALUES($1,'Same uploader',$2,$3)", row.channel, row.media, row.path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO videos(channel_row_id,uploader,media,video_path,deleted_at) VALUES($1,'Same uploader','file','/a/deleted.mp4',now())`, channelA); err != nil {
		t.Fatal(err)
	}
	q := db.New(tx)
	counts, err := q.GetChannelVideoCounts(ctx, &db.GetChannelVideoCountsParams{ChannelRowID: pgtype.UUID{Bytes: channelA, Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	if counts.TotalVideos != 2 || counts.PlayableVideos != 1 {
		t.Fatalf("channel A counts = %d/%d, want total 2 playable 1", counts.TotalVideos, counts.PlayableVideos)
	}
	other, err := q.GetChannelVideoCounts(ctx, &db.GetChannelVideoCountsParams{ChannelRowID: pgtype.UUID{Bytes: channelB, Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	if other.TotalVideos != 1 || other.PlayableVideos != 1 {
		t.Fatalf("same-uploader channel B counts = %d/%d, want total 1 playable 1", other.TotalVideos, other.PlayableVideos)
	}
}
