//go:build integration

package videoshows

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

func TestEffectiveShowsAndTenantScopedMutations(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable", DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := (&db.DatabaseConnection{Pool: pool}).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	tenant, owner, video, channel, channelShow, showA, showB := id(), id(), id(), id(), id(), id(), id()
	for _, show := range []pgtype.UUID{channelShow, showA, showB} {
		if _, err := pool.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,$2)`, show, "show-"+show.String()); err != nil {
			t.Fatal(err)
		}
	}
	legacyVideo := id()
	legacyTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = legacyTx.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,show_creator_id,tenant_id) VALUES($1,$2,$3,'legacy fixture',$4,$5)`, legacyVideo, "video-shows-legacy-"+legacyVideo.String(), owner, showA, tenant); err != nil {
		_ = legacyTx.Rollback(ctx)
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../db/sql/migrations/00145_video_shows.sql")
	if err != nil {
		_ = legacyTx.Rollback(ctx)
		t.Fatal(err)
	}
	backfillStart := strings.Index(string(migration), "INSERT INTO video_shows (video_id, show_creator_id, source, created_by)")
	if backfillStart < 0 {
		_ = legacyTx.Rollback(ctx)
		t.Fatal("migration has no legacy show backfill")
	}
	backfillEnd := strings.Index(string(migration[backfillStart:]), ";")
	if backfillEnd < 0 {
		_ = legacyTx.Rollback(ctx)
		t.Fatal("migration backfill statement is unterminated")
	}
	if _, err = legacyTx.Exec(ctx, string(migration[backfillStart:backfillStart+backfillEnd])); err != nil {
		_ = legacyTx.Rollback(ctx)
		t.Fatal(err)
	}
	var backfilledShow pgtype.UUID
	var backfilledSource string
	if err = legacyTx.QueryRow(ctx, `SELECT show_creator_id,source FROM video_shows WHERE video_id=$1`, legacyVideo).Scan(&backfilledShow, &backfilledSource); err != nil {
		_ = legacyTx.Rollback(ctx)
		t.Fatal(err)
	}
	if backfilledShow != showA || backfilledSource != "manual" {
		_ = legacyTx.Rollback(ctx)
		t.Fatalf("legacy backfill show=%v source=%s", backfilledShow, backfilledSource)
	}
	if err = legacyTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,creator_id) VALUES($1,'integration',$2,$3)`, channel, channel.String(), channelShow); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,channel_row_id,tenant_id) VALUES($1,$2,$3,'fixture',$4,$5)`, video, "video-shows-"+video.String(), owner, channel, tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM videos WHERE id=$1`, video)
		_, _ = pool.Exec(context.Background(), `DELETE FROM channels WHERE id=$1`, channel)
		_, _ = pool.Exec(context.Background(), `DELETE FROM creators WHERE id=ANY($1::uuid[])`, []pgtype.UUID{channelShow, showA, showB})
	})
	svc := New(pool)
	var fallback pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT show_creator_id FROM effective_video_shows WHERE video_id=$1`, video).Scan(&fallback); err != nil || fallback != channelShow {
		t.Fatalf("channel fallback=%v err=%v", fallback, err)
	}
	date := time.Date(2026, time.October, 16, 0, 0, 0, 0, time.UTC)
	ep := int32(209)
	confidence := float32(.91)
	preview, err := svc.Link(ctx, LinkInput{VideoID: video, ShowCreatorID: showA, TenantID: tenant, Source: "auto", Confidence: &confidence, EpisodeNumber: &ep, EpisodeDate: &date}, true)
	if err != nil || !preview.DryRun || !preview.Changed {
		t.Fatalf("link dry-run=%+v err=%v", preview, err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM video_shows WHERE video_id=$1`, video).Scan(&count); err != nil || count != 0 {
		t.Fatalf("dry-run wrote links count=%d err=%v", count, err)
	}
	if _, err := svc.Link(ctx, LinkInput{VideoID: video, ShowCreatorID: showA, TenantID: tenant, Source: "auto", Confidence: &confidence, EpisodeNumber: &ep, EpisodeDate: &date}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Link(ctx, LinkInput{VideoID: video, ShowCreatorID: showB, TenantID: tenant, Source: "manual"}, false); err != nil {
		t.Fatal(err)
	}
	var explicit int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM effective_video_shows WHERE video_id=$1`, video).Scan(&explicit); err != nil || explicit != 2 {
		t.Fatalf("explicit override count=%d err=%v", explicit, err)
	}
	var actualDate time.Time
	var actualEpisode int32
	var actualConfidence float32
	if err := pool.QueryRow(ctx, `SELECT episode_date,episode_number,confidence FROM video_shows WHERE video_id=$1 AND show_creator_id=$2`, video, showA).Scan(&actualDate, &actualEpisode, &actualConfidence); err != nil {
		t.Fatal(err)
	}
	if actualDate.Format("2006-01-02") != date.Format("2006-01-02") || actualEpisode != ep || actualConfidence != confidence {
		t.Fatalf("metadata date=%s episode=%d confidence=%f", actualDate, actualEpisode, actualConfidence)
	}
	var cache, expected pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT show_creator_id FROM videos WHERE id=$1`, video).Scan(&cache); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT show_creator_id FROM video_shows WHERE video_id=$1 ORDER BY created_at,show_creator_id LIMIT 1`, video).Scan(&expected); err != nil {
		t.Fatal(err)
	}
	if cache != expected {
		t.Fatalf("legacy cache=%v expected deterministic=%v", cache, expected)
	}
	if _, err := svc.Unlink(ctx, video, showA, tenant, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Unlink(ctx, video, showA, tenant, false); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM effective_video_shows WHERE video_id=$1`, video).Scan(&explicit); err != nil || explicit != 1 {
		t.Fatalf("one explicit remains count=%d err=%v", explicit, err)
	}
	if _, err := svc.Unlink(ctx, video, showB, tenant, false); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT show_creator_id FROM effective_video_shows WHERE video_id=$1`, video).Scan(&fallback); err != nil || fallback != channelShow {
		t.Fatalf("unlink-last fallback=%v err=%v", fallback, err)
	}
	if err := pool.QueryRow(ctx, `SELECT show_creator_id FROM videos WHERE id=$1`, video).Scan(&cache); err != nil {
		t.Fatal(err)
	}
	if cache.Valid {
		t.Fatalf("legacy cache should clear with last explicit link, got %v", cache)
	}
	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, show := range []pgtype.UUID{showA, showB} {
		show := show
		go func() {
			<-start
			_, err := svc.Link(ctx, LinkInput{VideoID: video, ShowCreatorID: show, TenantID: tenant, Source: "manual"}, false)
			errs <- err
		}()
	}
	close(start)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM video_shows WHERE video_id=$1`, video).Scan(&count); err != nil || count != 2 {
		t.Fatalf("concurrent links count=%d err=%v", count, err)
	}
	if err := pool.QueryRow(ctx, `SELECT show_creator_id FROM videos WHERE id=$1`, video).Scan(&cache); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT show_creator_id FROM video_shows WHERE video_id=$1 ORDER BY created_at,show_creator_id LIMIT 1`, video).Scan(&expected); err != nil {
		t.Fatal(err)
	}
	if cache != expected {
		t.Fatalf("concurrent legacy cache=%v expected=%v", cache, expected)
	}
	otherTenant := id()
	if _, err := svc.Link(ctx, LinkInput{VideoID: video, ShowCreatorID: showA, TenantID: otherTenant, Source: "manual"}, false); !errors.Is(err, ErrVideoNotFound) {
		t.Fatalf("cross-tenant link error=%v", err)
	}
	if err := svc.ReplaceLegacy(ctx, video, otherTenant, &showA, ""); !errors.Is(err, ErrVideoNotFound) {
		t.Fatalf("cross-tenant legacy replace error=%v", err)
	}
}
