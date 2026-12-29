package ingest

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// TestOpenCaptureRecoveryPostgres uses an isolated schema on the disposable
// integration database, so it exercises the real sqlc statements and trigger.
func TestOpenCaptureRecoveryPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EXTENSION_MARK_TEST_DSN"))
	if dsn == "" {
		t.Skip("EXTENSION_MARK_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	schema := "capture_lifecycle_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") }()
	if _, err := conn.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatal(err)
	}
	fixture := `
CREATE TYPE job_status AS ENUM ('queued','processing','succeeded','failed');
CREATE TABLE videos (
 id uuid PRIMARY KEY, video_path text, duration_seconds integer,
 playable_through double precision, ingest_open boolean NOT NULL DEFAULT false,
 updated_at timestamptz NOT NULL DEFAULT now(), probe_data jsonb
);
CREATE TABLE download_jobs (id uuid PRIMARY KEY, video_id uuid, status job_status NOT NULL);
CREATE TABLE ingest_jobs (download_job_id uuid, status job_status NOT NULL, asset_scope text);
CREATE OR REPLACE FUNCTION repair_duration_from_probe() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE d text; seconds numeric;
BEGIN
 IF NEW.ingest_open OR (TG_OP = 'UPDATE' AND OLD.ingest_open) THEN RETURN NEW; END IF;
 IF NEW.duration_seconds IS NULL OR NEW.duration_seconds<=0 THEN
  d:=NEW.probe_data->'format'->>'duration';
  IF length(d)<32 AND d ~ '^[0-9]+([.][0-9]+)?$' THEN
   seconds:=ceil(d::numeric);
   IF seconds>0 AND seconds<2147483647 THEN NEW.duration_seconds:=seconds::integer; END IF;
  END IF;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER videos_duration_from_probe BEFORE INSERT OR UPDATE OF duration_seconds,probe_data ON videos
FOR EACH ROW EXECUTE FUNCTION repair_duration_from_probe();
CREATE OR REPLACE FUNCTION notify_video_playable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.video_path IS DISTINCT FROM OLD.video_path
    OR NEW.playable_through IS DISTINCT FROM OLD.playable_through
    OR NEW.duration_seconds IS DISTINCT FROM OLD.duration_seconds
    OR NEW.ingest_open IS DISTINCT FROM OLD.ingest_open THEN
  PERFORM pg_notify('video_playable', NEW.id::text);
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER videos_playable_notify_trigger AFTER UPDATE OF video_path,playable_through,duration_seconds,ingest_open ON videos
FOR EACH ROW EXECUTE FUNCTION notify_video_playable();`
	if _, err := conn.Exec(ctx, fixture); err != nil {
		t.Fatal(err)
	}
	q := db.New(conn)
	makeID := func() pgtype.UUID {
		var id pgtype.UUID
		if err := id.Scan(uuid.NewString()); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insertOpen := func(id pgtype.UUID, path *string, probe string) {
		t.Helper()
		if _, err := conn.Exec(ctx, `INSERT INTO videos(id,video_path,ingest_open,updated_at,probe_data)
VALUES($1,$2,true,NOW()-INTERVAL '10 minutes',$3::jsonb)`, id, path, probe); err != nil {
			t.Fatal(err)
		}
	}

	// A processing owner blocks recovery even when its heartbeat timestamp is old.
	owned := makeID()
	ownerJob := makeID()
	path := "/archive/owned.mp4"
	insertOpen(owned, &path, `{}`)
	if _, err := conn.Exec(ctx, `INSERT INTO download_jobs(id,video_id,status) VALUES($1,$2,'processing')`, ownerJob, owned); err != nil {
		t.Fatal(err)
	}
	rows, err := q.ListStaleOpenCaptureVideos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == owned {
			t.Fatal("processing owner was included in stale recovery")
		}
	}

	// The download is finished, but a long remux still owns the DVR.
	if _, err := conn.Exec(ctx, "UPDATE download_jobs SET status='succeeded' WHERE id=$1", ownerJob); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO ingest_jobs VALUES($1,'processing',null)", ownerJob); err != nil {
		t.Fatal(err)
	}
	if pending, err := q.ListStaleOpenCaptureVideos(ctx); err != nil {
		t.Fatal(err)
	} else {
		for _, r := range pending {
			if r.ID == owned {
				t.Fatal("DVR treated as stale during archive conversion")
			}
		}
	}

	// A row changed after its probe snapshot cannot be closed with the old path/version.
	changed := makeID()
	oldPath := "/archive/before.mp4"
	insertOpen(changed, &oldPath, `{}`)
	rows, err = q.ListStaleOpenCaptureVideos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var expected *db.ListStaleOpenCaptureVideosRow
	for _, row := range rows {
		if row.ID == changed {
			expected = row
			break
		}
	}
	if expected == nil {
		t.Fatal("ownerless stale row was not listed")
	}
	if _, err := conn.Exec(ctx, `UPDATE videos SET video_path='/archive/after.mp4',updated_at=NOW() WHERE id=$1`, changed); err != nil {
		t.Fatal(err)
	}
	duration := int32(40)
	count, err := q.CloseStaleOpenCaptureVideo(ctx, &db.CloseStaleOpenCaptureVideoParams{
		ID: expected.ID, ExpectedUpdatedAt: expected.UpdatedAt, ExpectedVideoPath: expected.VideoPath, DurationSeconds: &duration,
	})
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("stale snapshot closed changed row: rows=%d", count)
	}
	var stillOpen bool
	if err := conn.QueryRow(ctx, `SELECT ingest_open FROM videos WHERE id=$1`, changed).Scan(&stillOpen); err != nil {
		t.Fatal(err)
	}
	if !stillOpen {
		t.Fatal("changed row was closed")
	}

	// A final probe closes an ownerless row with its known duration.
	known := makeID()
	knownPath := "/archive/known.mp4"
	insertOpen(known, &knownPath, `{}`)
	rows, err = q.ListStaleOpenCaptureVideos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var knownRow *db.ListStaleOpenCaptureVideosRow
	for _, row := range rows {
		if row.ID == known {
			knownRow = row
			break
		}
	}
	if knownRow == nil {
		t.Fatal("known stale row was not listed")
	}
	if _, err := conn.Exec(ctx, `LISTEN video_playable`); err != nil {
		t.Fatal(err)
	}
	duration = 73
	count, err = q.CloseStaleOpenCaptureVideo(ctx, &db.CloseStaleOpenCaptureVideoParams{
		ID: knownRow.ID, ExpectedUpdatedAt: knownRow.UpdatedAt, ExpectedVideoPath: knownRow.VideoPath, DurationSeconds: &duration,
	})
	if err != nil || count != 1 {
		t.Fatalf("known close rows=%d err=%v", count, err)
	}
	notification, err := conn.WaitForNotification(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if notification.Channel != "video_playable" || notification.Payload != known.String() {
		t.Fatalf("playable notification channel=%q payload=%q", notification.Channel, notification.Payload)
	}
	var gotDuration int32
	var gotPlayable float64
	if err := conn.QueryRow(ctx, `SELECT duration_seconds,playable_through FROM videos WHERE id=$1`, known).Scan(&gotDuration, &gotPlayable); err != nil {
		t.Fatal(err)
	}
	if gotDuration != 73 || gotPlayable != 73 {
		t.Fatalf("known close duration=%d playable=%f", gotDuration, gotPlayable)
	}

	// Closing after a failed/unknown probe leaves duration unset even when probe_data
	// contains a partial duration that the repair trigger would otherwise infer.
	unknown := makeID()
	unknownPath := "/archive/unknown.mp4"
	insertOpen(unknown, &unknownPath, `{"format":{"duration":"999.0"}}`)
	if err := q.CloseVideoIngest(ctx, &db.CloseVideoIngestParams{ID: unknown}); err != nil {
		t.Fatal(err)
	}
	var open bool
	var nullableDuration *int32
	if err := conn.QueryRow(ctx, `SELECT ingest_open,duration_seconds FROM videos WHERE id=$1`, unknown).Scan(&open, &nullableDuration); err != nil {
		t.Fatal(err)
	}
	if open || nullableDuration != nil {
		t.Fatalf("unknown close open=%v duration=%v", open, nullableDuration)
	}

	// Ordinary inserts still recover a full duration from probe data, and the
	// trigger does not read OLD for INSERT events.
	ordinary := makeID()
	if _, err := conn.Exec(ctx, `INSERT INTO videos(id,probe_data) VALUES($1,'{"format":{"duration":"12.1"}}')`, ordinary); err != nil {
		t.Fatal(err)
	}
	var repaired int32
	if err := conn.QueryRow(ctx, `SELECT duration_seconds FROM videos WHERE id=$1`, ordinary).Scan(&repaired); err != nil {
		t.Fatal(err)
	}
	if repaired != 13 {
		t.Fatalf("ordinary probe repair duration=%d", repaired)
	}

	if err := conn.Ping(ctx); err != nil {
		t.Fatal(fmt.Errorf("disposable schema connection: %w", err))
	}
}
