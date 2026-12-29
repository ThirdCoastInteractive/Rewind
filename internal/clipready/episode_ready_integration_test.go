//go:build integration

package clipready

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/config"
	"thirdcoast.systems/rewind/internal/db"
)

const episodeReadyTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func TestEpisodeReadyFanoutIsAtomicAndRetryable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: episodeReadyTestDSN, DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx)
	if err := q.SetEpisodeReadyRetryCursor(ctx, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	download, webhook := uuid.New(), uuid.New()
	videoSrc := "episode-ready-" + video.String()
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, owner, owner.String(), owner.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = dbc.Exec(context.Background(), "DELETE FROM webhooks WHERE id=$1", webhook)
		_, _ = dbc.Exec(context.Background(), "DELETE FROM download_jobs WHERE id=$1", download)
		_, _ = dbc.Exec(context.Background(), "DELETE FROM videos WHERE id=$1", video)
		_, _ = dbc.Exec(context.Background(), "DELETE FROM users WHERE id=$1", owner)
	}()
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,uploader,duration_seconds,video_path,media,transcript_coverage)
		VALUES($1,$2,$3,'Fixture episode','Fixture channel',10,'/fixture.mp4','file',1)`, video, videoSrc, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO download_jobs(id,url,archived_by,status,video_id,finish_partial,finished_at)
		VALUES($1,$2,$3,'succeeded',$4,false,NOW())`, download, "https://example.test/episode", owner, video); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues,coverage,source)
		VALUES($1,'en','vtt','hello world','fixture',
		 '[{"start":0,"end":10,"text":"hello world","words":[{"w":"hello","start":0,"end":1},{"w":"world","start":1,"end":2}]}]'::jsonb,
		 '[[0,10]]'::jsonb,'whisper')`, video); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO webhooks(id,user_id,url,event_types,secret) VALUES($1,$2,'https://example.test/hook','{episode.ready}','fixture-secret')`, webhook, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `DROP TRIGGER IF EXISTS fail_episode_delivery_fixture ON webhook_deliveries; DROP FUNCTION IF EXISTS fail_episode_delivery_fixture();
		CREATE FUNCTION fail_episode_delivery_fixture() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'fixture fanout failure'; END $$;
		CREATE TRIGGER fail_episode_delivery_fixture BEFORE INSERT ON webhook_deliveries FOR EACH ROW EXECUTE FUNCTION fail_episode_delivery_fixture()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = dbc.Exec(context.Background(), `DROP TRIGGER IF EXISTS fail_episode_delivery_fixture ON webhook_deliveries`)
		_, _ = dbc.Exec(context.Background(), `DROP FUNCTION IF EXISTS fail_episode_delivery_fixture()`)
	})
	if err := RetryPendingEpisodeReady(ctx, q, 100); err == nil {
		t.Fatal("expected fanout failure from the retry sweep")
	}
	var count int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM domain_events WHERE video_id=$1 AND type='episode.ready'`, video).Scan(&count); err != nil || count != 0 {
		t.Fatalf("event survived failed fanout: count=%d err=%v", count, err)
	}
	if _, err := dbc.Exec(ctx, `DROP TRIGGER fail_episode_delivery_fixture ON webhook_deliveries; DROP FUNCTION fail_episode_delivery_fixture()`); err != nil {
		t.Fatal(err)
	}
	if err := RetryPendingEpisodeReady(ctx, q, 100); err != nil {
		t.Fatal(err)
	}
	if err := MaybeEpisodeReady(ctx, q, video); err != nil {
		t.Fatal(err)
	}
	var payload []byte
	if err := dbc.QueryRow(ctx, `SELECT data FROM domain_events WHERE video_id=$1 AND type='episode.ready'`, video).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	if got["video_id"] != video.String() || got["title"] != "Fixture episode" || got["channel"] != "Fixture channel" || got["url"] != videoSrc || got["duration_s"] != float64(10) {
		t.Fatalf("wrong episode.ready payload: %s", payload)
	}
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM webhook_deliveries d JOIN domain_events e ON e.id=d.event_id WHERE e.video_id=$1 AND e.type='episode.ready'`, video).Scan(&count); err != nil || count != 1 {
		t.Fatalf("deliveries=%d err=%v", count, err)
	}
}

func TestEpisodeReadyArchiveFirstWaitsForTranscriptAndIsIdempotent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: episodeReadyTestDSN, DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx)
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	download := uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, owner, owner.String(), owner.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = dbc.Exec(context.Background(), "DELETE FROM download_jobs WHERE id=$1", download)
		_, _ = dbc.Exec(context.Background(), "DELETE FROM videos WHERE id=$1", video)
		_, _ = dbc.Exec(context.Background(), "DELETE FROM users WHERE id=$1", owner)
	}()
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,uploader,duration_seconds,video_path,media,transcript_coverage)
		VALUES($1,$2,$3,'Archive first','Channel',10,'/fixture.mp4','file',0)`, video, "archive-first-"+video.String(), owner); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO download_jobs(id,url,archived_by,status,video_id,finish_partial,finished_at)
		VALUES($1,'https://example.test/episode',$2,'succeeded',$3,false,NOW())`, download, owner, video); err != nil {
		t.Fatal(err)
	}
	if n, err := q.MarkEpisodeReadyEligible(ctx, video); err != nil || n != 1 {
		t.Fatalf("mark eligible rows=%d err=%v", n, err)
	}
	if err := MaybeEpisodeReady(ctx, q, video); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM domain_events WHERE video_id=$1 AND type='episode.ready'`, video).Scan(&count); err != nil || count != 0 {
		t.Fatalf("premature event count=%d err=%v", count, err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE videos SET transcript_coverage=1 WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues,coverage,source)
		VALUES($1,'en','vtt','hello','fixture',
		 '[{"start":0,"end":10,"text":"hello","words":[{"w":"hello","start":0,"end":1}]}]'::jsonb,
		 '[[0,10]]'::jsonb,'whisper')`, video); err != nil {
		t.Fatal(err)
	}
	if err := MaybeEpisodeReady(ctx, q, video); err != nil {
		t.Fatal(err)
	}
	if err := MaybeEpisodeReady(ctx, q, video); err != nil {
		t.Fatal(err)
	}
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM domain_events WHERE video_id=$1 AND type='episode.ready'`, video).Scan(&count); err != nil || count != 1 {
		t.Fatalf("idempotent event count=%d err=%v", count, err)
	}
}

func TestEpisodeReadyRejectsHistoricalAndPartialDownloads(t *testing.T) {
	ctx := context.Background()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: episodeReadyTestDSN, DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, owner, owner.String(), owner.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = dbc.Exec(context.Background(), "DELETE FROM users WHERE id=$1", owner) }()
	for _, tc := range []struct {
		name          string
		status        string
		finishedAt    string
		finishPartial bool
	}{
		{name: "historical", status: "succeeded", finishedAt: "2020-01-01T00:00:00Z"},
		{name: "partial", status: "succeeded", finishedAt: "now", finishPartial: true},
		{name: "failed", status: "failed", finishedAt: "now"},
		{name: "cancelled", status: "cancelled", finishedAt: "now"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
			download := uuid.New()
			if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,duration_seconds,video_path,media)
				VALUES($1,$2,$3,'Excluded',10,'/fixture.mp4','file')`, video, "excluded-"+video.String(), owner); err != nil {
				t.Fatal(err)
			}
			if _, err := dbc.Exec(ctx, `INSERT INTO download_jobs(id,url,archived_by,status,video_id,finish_partial,finished_at)
				VALUES($1,'https://example.test/excluded',$2,$4,$3,$5,$6::timestamptz)`, download, owner, video, tc.status, tc.finishPartial, tc.finishedAt); err != nil {
				t.Fatal(err)
			}
			if n, err := dbc.Queries(ctx).MarkEpisodeReadyEligible(ctx, video); err != nil || n != 0 {
				t.Fatalf("eligible rows=%d err=%v", n, err)
			}
			_, _ = dbc.Exec(ctx, "DELETE FROM download_jobs WHERE id=$1", download)
			_, _ = dbc.Exec(ctx, "DELETE FROM videos WHERE id=$1", video)
		})
	}
}

func TestEpisodeReadyMigrationsFreshSchema(t *testing.T) {
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, episodeReadyTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "episode_ready_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, `CREATE SCHEMA "`+schema+`"`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = admin.Exec(context.Background(), `DROP SCHEMA "`+schema+`" CASCADE`) }()
	config, err := pgxpool.ParseConfig(episodeReadyTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	p, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	goose.SetBaseFS(os.DirFS(filepath.Join(root, "internal", "db")))
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	goose.SetTableName(schema + ".goose_db_version")
	defer goose.SetTableName("goose_db_version")
	std := stdlib.OpenDBFromPool(p)
	defer std.Close()
	if err := goose.UpToContext(ctx, std, "sql/migrations", 180); err != nil {
		t.Fatal(err)
	}
	var eligibleRows int64
	if err := p.QueryRow(ctx, `SELECT count(*) FROM videos WHERE episode_ready_eligible_at IS NOT NULL`).Scan(&eligibleRows); err != nil {
		t.Fatalf("episode eligibility column missing: %v", err)
	}
	var retryCursor bool
	if err := p.QueryRow(ctx, `SELECT retry_after_id IS NULL FROM episode_ready_settings WHERE singleton`).Scan(&retryCursor); err != nil || !retryCursor {
		t.Fatalf("retry cursor schema/value: null=%v err=%v", retryCursor, err)
	}
}

func TestEpisodeReadySweepCursorDoesNotStarveLaterRows(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := application.OpenDBPoolWithRetry(ctx, config.Config{DatabaseDSN: episodeReadyTestDSN, DatabaseRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dbc := &db.DatabaseConnection{Pool: pool}
	if err := dbc.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx)
	if err := q.SetEpisodeReadyRetryCursor(ctx, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, owner, owner.String(), owner.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = dbc.Exec(context.Background(), "DELETE FROM users WHERE id=$1", owner) }()
	created := make([]pgtype.UUID, 0, 102)
	addCandidate := func(id uuid.UUID, source string, complete bool) {
		t.Helper()
		video := pgtype.UUID{Bytes: id, Valid: true}
		created = append(created, video)
		download := uuid.New()
		if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,uploader,duration_seconds,video_path,media,transcript_coverage)
			VALUES($1,$2,$3,'Sweep fixture','Channel',10,'/fixture.mp4','file',1)`, video, source, owner); err != nil {
			t.Fatal(err)
		}
		if _, err := dbc.Exec(ctx, `INSERT INTO download_jobs(id,url,archived_by,status,video_id,finish_partial,finished_at)
			VALUES($1,'https://example.test/sweep',$2,'succeeded',$3,false,NOW())`, download, owner, video); err != nil {
			t.Fatal(err)
		}
		if n, err := q.MarkEpisodeReadyEligible(ctx, video); err != nil || n != 1 {
			t.Fatalf("eligible rows=%d err=%v", n, err)
		}
		coverage := `[[0,1]]`
		if complete {
			coverage = `[[0,10]]`
		}
		if _, err := dbc.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues,coverage,source)
			VALUES($1,'en','vtt','hello','fixture',
			 '[{"start":0,"end":10,"text":"hello","words":[{"w":"hello","start":0,"end":1}]}]'::jsonb,
			 $2::jsonb,'whisper')`, video, coverage); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 101; i++ {
		id, err := uuid.Parse(fmt.Sprintf("10000000-0000-4000-8000-%012d", i))
		if err != nil {
			t.Fatal(err)
		}
		addCandidate(id, "sweep-incomplete-"+id.String(), false)
	}
	readyID, err := uuid.Parse("f0000000-0000-4000-8000-000000000001")
	if err != nil {
		t.Fatal(err)
	}
	addCandidate(readyID, "sweep-ready-"+readyID.String(), true)
	defer func() {
		for _, id := range created {
			_, _ = dbc.Exec(context.Background(), "DELETE FROM download_jobs WHERE video_id=$1", id)
			_, _ = dbc.Exec(context.Background(), "DELETE FROM videos WHERE id=$1", id)
		}
	}()
	if err := RetryPendingEpisodeReady(ctx, q, 100); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM domain_events WHERE video_id=$1 AND type='episode.ready'`, pgtype.UUID{Bytes: readyID, Valid: true}).Scan(&count); err != nil || count != 0 {
		t.Fatalf("later row should remain after first bounded page: count=%d err=%v", count, err)
	}
	if err := RetryPendingEpisodeReady(ctx, q, 100); err != nil {
		t.Fatal(err)
	}
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM domain_events WHERE video_id=$1 AND type='episode.ready'`, pgtype.UUID{Bytes: readyID, Valid: true}).Scan(&count); err != nil || count != 1 {
		t.Fatalf("later completed row starved: count=%d err=%v", count, err)
	}
}
