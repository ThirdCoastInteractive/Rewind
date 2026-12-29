//go:build integration

package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
)

func cleanupTestDB(t *testing.T) (*db.DatabaseConnection, context.Context) {
	t.Helper()
	ctx := context.Background()
	const dsn = "postgres://rewind_test:disposable-test-only@localhost:15439/rewind_test?sslmode=disable"
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	for _, ext := range []string{"pgcrypto", "pg_trgm", "vector", "pg_stat_statements"} {
		if _, err = admin.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS "+ext+" WITH SCHEMA public"); err != nil {
			t.Fatal(err)
		}
	}
	schema := "storage_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	var extensionNamespaces string
	if err := admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname), ','), '')
		FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&extensionNamespaces); err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + "," + extensionNamespaces + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	dbc := &db.DatabaseConnection{Pool: pool}
	t.Cleanup(func() {
		dbc.Close()
		// This is the isolated integration database and the schema name was
		// created by this fixture. Do not leave one full migration set per test.
		cleanup, err := pgxpool.New(context.Background(), dsn)
		if err != nil {
			t.Errorf("open test schema cleanup: %v", err)
			return
		}
		defer cleanup.Close()
		if _, err := cleanup.Exec(context.Background(), "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})
	goose.SetTableName(schema + ".goose_db_version")
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	if err != nil {
		t.Fatal(err)
	}
	return dbc, ctx
}

func TestCleanupMigrationReconcilesPreviouslyAppliedSchema(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	// Reproduce the older deployed form of migration 227, then apply the
	// forward migration to the same isolated schema.
	_, err := dbc.Exec(ctx, `DROP TRIGGER storage_guard_media_release ON videos;
DROP FUNCTION storage_guard_media_release();
DROP TRIGGER storage_guard_scheduled_video_delete ON videos;
DROP FUNCTION storage_guard_scheduled_video_delete();
ALTER TABLE storage_cleanup_items DROP COLUMN next_attempt_at`)
	if err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile(filepath.Join("..", "db", "sql", "migrations", "00233_storage_cleanup_reconcile.sql"))
	if err != nil {
		t.Fatal(err)
	}
	up := strings.SplitN(string(migration), "-- +goose Down", 2)[0]
	if _, err := dbc.Exec(ctx, up); err != nil {
		t.Fatalf("reconcile old schema: %v", err)
	}
	// Applying the reconciliation to a fresh schema is also safe.
	if _, err := dbc.Exec(ctx, up); err != nil {
		t.Fatalf("reconcile already-current schema: %v", err)
	}
	video, user := uuid.New(), uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$3,decode('00','hex'))`, user, user.String(), user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,deleted_at) VALUES($1,$2,$3,'fixture',now())`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `DELETE FROM videos WHERE id=$1`, video); err == nil {
		t.Fatal("scheduled video deletion bypassed the cleanup worker")
	}
	video2 := uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'fixture')`, video2, video2.String(), user); err != nil {
		t.Fatal(err)
	}
	project := uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,document) VALUES($1,$2,$3::jsonb)`, project, user, fmt.Sprintf(`{"segments":[{"video_id":%q}]}`, video2)); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE videos SET media='metadata' WHERE id=$1`, video2); err == nil {
		t.Fatal("referenced media was released")
	}
	if _, err := dbc.Exec(ctx, `UPDATE stitch_projects SET review_status='review' WHERE id=$1`, project); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE stitch_projects SET archived_at=now() WHERE id=$1`, project); err == nil {
		t.Fatal("project in review was archived")
	}
	var present bool
	if err := dbc.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='storage_cleanup_items' AND column_name='next_attempt_at')`).Scan(&present); err != nil || !present {
		t.Fatalf("retry column present = %v, error = %v", present, err)
	}
}

func TestCleanupClaimAndChannelFanoutIntegration(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	user, channel, video1, video2, deletion := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO channels(id,platform,identity_key,uploader,deleted_at,purge_after) VALUES($1,'fixture',$2,'cleanup-fixture',now(),now()-interval '1 hour')`, channel, channel.String()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{video1, video2} {
		if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,uploader,channel_row_id,deleted_at,purge_after) VALUES($1,$2,$3,'fixture','cleanup-fixture',$4,now(),now()-interval '1 hour')`, id, id.String(), user, channel); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_deletions(id,target_kind,target_id,actor,dry_run,force,status) VALUES($1,'channel',$2,'test',false,false,'pending')`, deletion, channel); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := QueueDueCleanup(ctx, dbc, time.Now().Add(time.Second), root); err != nil {
		t.Fatal(err)
	}
	var count int
	var item uuid.UUID
	if err := dbc.QueryRow(ctx, `SELECT count(*),min(id::text)::uuid FROM storage_cleanup_items WHERE deletion_id=$1`, deletion).Scan(&count, &item); err != nil || count != 2 {
		t.Fatalf("queue count=%d err=%v", count, err)
	}
	if _, err := ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err == nil {
		t.Fatal("cleanup claim succeeded without a verified snapshot")
	}
	if _, err := dbc.Exec(ctx, `UPDATE storage_cleanup_items SET snapshot_ready=true WHERE deletion_id=$1`, deletion); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `CREATE TABLE unguarded_cleanup_fixture (video_id uuid REFERENCES videos(id))`); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err == nil {
		t.Fatal("claim accepted an unguarded video foreign key")
	}
	if _, err := dbc.Exec(ctx, `DROP TABLE unguarded_cleanup_fixture`); err != nil {
		t.Fatal(err)
	}
	var targetVideo uuid.UUID
	if err := dbc.QueryRow(ctx, `SELECT video_id FROM storage_cleanup_items WHERE id=$1`, item).Scan(&targetVideo); err != nil {
		t.Fatal(err)
	}
	job := uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status) VALUES($1,$2,'transcribe','queued')`, job, targetVideo); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err == nil {
		t.Fatal("claim accepted an active analysis job")
	}
	if _, err := dbc.Exec(ctx, `UPDATE ml_jobs SET status='succeeded' WHERE id=$1`, job); err != nil {
		t.Fatal(err)
	}
	claim, err := ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if claim.ItemID != item || claim.MediaRoot != root {
		t.Fatalf("claim=%+v", claim)
	}
	if _, err := dbc.Exec(ctx, `UPDATE channels SET protected=true WHERE id=$1`, channel); err == nil {
		t.Fatal("claimed channel accepted protection change")
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,0,1,1,$3,'late')`, uuid.New(), claim.VideoID, user); err == nil {
		t.Fatal("claimed video accepted a new clip")
	}
}

func TestPurgeRejectsConcurrentProjectSourceWithoutTableLock(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	user, channel, video, deletion := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$3,decode('00','hex'))`, user, user.String(), user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO channels(id,platform,identity_key) VALUES($1,'fixture',$2)`, channel, channel.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,channel_row_id,deleted_at,purge_after) VALUES($1,$2,$3,'fixture',$4,now(),now()-interval '1 hour')`, video, video.String(), user, channel); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_deletions(id,target_kind,target_id,actor,dry_run,force,status) VALUES($1,'video',$2,'test',false,false,'pending')`, deletion, video); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source.mp4"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	item := uuid.New()
	if err := markCleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	if err := snapshotCleanupFiles(root, video, item, []string{"source.mp4"}); err != nil {
		t.Fatal(err)
	}
	stamps, err := stampCleanupSnapshot(root, item, []string{"source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(stamps)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_cleanup_items(id,deletion_id,video_id,media_root,files,snapshot_ready) VALUES($1,$2,$3,$4,$5,true)`, item, deletion, video, root, raw); err != nil {
		t.Fatal(err)
	}
	lock, err := dbc.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	var pid int
	if err := lock.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec(ctx, `LOCK TABLE clips IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	purge := make(chan error, 1)
	go func() { _, err := PurgeDue(ctx, dbc, time.Now().Add(time.Second), root); purge <- err }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting bool
		if err := dbc.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("purge never reached planning")
		}
		time.Sleep(20 * time.Millisecond)
	}
	projectResult := make(chan error, 1)
	go func() {
		_, err := dbc.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,document) VALUES($1,$2,$3::jsonb)`, uuid.New(), user, fmt.Sprintf(`{"segments":[{"video_id":%q}]}`, video))
		projectResult <- err
	}()
	select {
	case err := <-projectResult:
		t.Fatalf("source insert did not wait: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := lock.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-purge; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-projectResult:
		if err == nil {
			t.Fatal("project retained a deleted source")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("project insert stayed blocked")
	}
}

func TestCleanupRestoresUntilClaimIntegration(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user, deletion, item := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,deleted_at,purge_after) VALUES($1,$2,$3,'fixture',now()-interval '2 hours',now()-interval '1 hour')`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_deletions(id,target_kind,target_id,actor,dry_run,force,status) VALUES($1,'video',$2,'test',false,false,'pending')`, deletion, video); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_cleanup_items(id,deletion_id,video_id,media_root) VALUES($1,$2,$3,$4)`, item, deletion, video, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, dbc, Video, video); err != nil {
		t.Fatalf("restore before claim after grace: %v", err)
	}
	var itemState, parentState string
	if err := dbc.QueryRow(ctx, `SELECT i.state,d.status FROM storage_cleanup_items i JOIN storage_deletions d ON d.id=i.deletion_id WHERE i.id=$1`, item).Scan(&itemState, &parentState); err != nil {
		t.Fatal(err)
	}
	if itemState != "cancelled" || parentState != "restored" {
		t.Fatalf("restore states = %q %q", itemState, parentState)
	}
}

func TestRearchiveRestoresOnlyNewerExplicitRequestIntegration(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user, other, deletion, job := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{user, other} {
		if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$3,decode('00','hex'))`, id, id.String(), id.String()+"@example.test"); err != nil {
			t.Fatal(err)
		}
	}
	deletedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,deleted_at,purge_after)
		VALUES($1,$2,$3,'fixture',$4,$4::timestamptz+interval '1 day')`, video, video.String(), user, deletedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_deletions(id,target_kind,target_id,actor,dry_run,force,status,created_at)
		VALUES($1,'video',$2,$3,false,false,'pending',$4)`, deletion, video, user.String(), deletedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_cleanup_items(deletion_id,video_id,media_root) VALUES($1,$2,$3)`, deletion, video, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	id := pgtype.UUID{Bytes: video, Valid: true}
	downloadID := pgtype.UUID{Bytes: job, Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO download_jobs(id,url,archived_by,status,created_at,kind)
		VALUES($1,'https://example.test/video',$2,'succeeded',$3,'video')`, job, other, deletedAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO user_download_requests(user_id,download_job_id) VALUES($1,$2)`, other, job); err != nil {
		t.Fatal(err)
	}
	if err := RestoreVideoForRearchive(ctx, dbc, id, downloadID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("other user's download should not restore: %v", err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE download_jobs SET archived_by=$2, created_at=$3 WHERE id=$1`, job, user, deletedAt.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO user_download_requests(user_id,download_job_id) VALUES($1,$2)`, user, job); err != nil {
		t.Fatal(err)
	}
	if err := RestoreVideoForRearchive(ctx, dbc, id, downloadID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("older download should not restore: %v", err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE download_jobs SET created_at=$2 WHERE id=$1`, job, deletedAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := RestoreVideoForRearchive(ctx, dbc, id, downloadID); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Queries(ctx).GetVideoPreviewMetadata(ctx, id); err != nil {
		t.Fatalf("restored video should be visible: %v", err)
	}
	var itemState, deletionStatus string
	if err := dbc.QueryRow(ctx, `SELECT i.state,d.status FROM storage_cleanup_items i JOIN storage_deletions d ON d.id=i.deletion_id WHERE d.id=$1`, deletion).Scan(&itemState, &deletionStatus); err != nil {
		t.Fatal(err)
	}
	if itemState != "cancelled" || deletionStatus != "restored" {
		t.Fatalf("cleanup states = %q %q", itemState, deletionStatus)
	}
}

func TestPreparedCleanupRecoversAfterQuarantineRename(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user, deletion, item := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source.mp4"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,deleted_at,purge_after) VALUES($1,$2,$3,'fixture',now()-interval '2 hours',now()-interval '1 hour')`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_deletions(id,target_kind,target_id,actor,dry_run,force,status) VALUES($1,'video',$2,'test',false,false,'pending')`, deletion, video); err != nil {
		t.Fatal(err)
	}
	if err := markCleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	if err := snapshotCleanupFiles(root, video, item, []string{"source.mp4"}); err != nil {
		t.Fatal(err)
	}
	stamps, err := stampCleanupSnapshot(root, item, []string{"source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(stamps)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_cleanup_items(id,deletion_id,video_id,media_root,files,snapshot_ready) VALUES($1,$2,$3,$4,$5,true)`, item, deletion, video, root, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := cleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	// The database still says claimed, as it would after a crash after rename.
	if err := RunPreparedCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var state, parent string
	if err := dbc.QueryRow(ctx, `SELECT i.state,d.status FROM storage_cleanup_items i JOIN storage_deletions d ON d.id=i.deletion_id WHERE i.id=$1`, item).Scan(&state, &parent); err != nil {
		t.Fatal(err)
	}
	if state != "complete" || parent != "purged" {
		t.Fatalf("states=%q %q", state, parent)
	}
	if _, err := os.Lstat(filepath.Join(root, ".rewind-cleanup-snapshots", item.String())); !os.IsNotExist(err) {
		t.Fatalf("snapshot remains: %v", err)
	}
	if err := RunPreparedCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("completed retry: %v", err)
	}
}

func TestPreparedCleanupPreservesReplacedSource(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user, deletion, item := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source.mp4")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,deleted_at,purge_after) VALUES($1,$2,$3,'fixture',now()-interval '2 hours',now()-interval '1 hour')`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_deletions(id,target_kind,target_id,actor,dry_run,force,status) VALUES($1,'video',$2,'test',false,false,'pending')`, deletion, video); err != nil {
		t.Fatal(err)
	}
	if err := markCleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	if err := snapshotCleanupFiles(root, video, item, []string{"source.mp4"}); err != nil {
		t.Fatal(err)
	}
	stamps, err := stampCleanupSnapshot(root, item, []string{"source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(stamps)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_cleanup_items(id,deletion_id,video_id,media_root,files,snapshot_ready) VALUES($1,$2,$3,$4,$5,true)`, item, deletion, video, root, raw); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RunPreparedCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err == nil {
		t.Fatal("cleanup accepted replaced source")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "replacement" {
		t.Fatalf("replacement moved or removed: %q %v", data, err)
	}
	var count int
	if err := dbc.QueryRow(ctx, `SELECT count(*) FROM videos WHERE id=$1`, video).Scan(&count); err != nil || count != 1 {
		t.Fatalf("video count=%d err=%v", count, err)
	}
}

func TestPreparedCleanupRetainsSnapshotWhenFinalizationFails(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user, deletion, item := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source.mp4"), []byte("recoverable"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,deleted_at,purge_after) VALUES($1,$2,$3,'fixture',now()-interval '2 hours',now()-interval '1 hour')`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_deletions(id,target_kind,target_id,actor,dry_run,force,status) VALUES($1,'video',$2,'test',false,false,'pending')`, deletion, video); err != nil {
		t.Fatal(err)
	}
	if err := markCleanupDirectory(root, video, item); err != nil {
		t.Fatal(err)
	}
	if err := snapshotCleanupFiles(root, video, item, []string{"source.mp4"}); err != nil {
		t.Fatal(err)
	}
	stamps, err := stampCleanupSnapshot(root, item, []string{"source.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(stamps)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_cleanup_items(id,deletion_id,video_id,media_root,files,snapshot_ready) VALUES($1,$2,$3,$4,$5,true)`, item, deletion, video, root, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	// Simulate a new, unrecognized reference appearing after the claim.
	if _, err := dbc.Exec(ctx, `CREATE TABLE unknown_cleanup_fixture (video_id uuid REFERENCES videos(id))`); err != nil {
		t.Fatal(err)
	}
	if err := RunPreparedCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err == nil {
		t.Fatal("finalization accepted an unknown foreign key")
	}
	data, err := os.ReadFile(filepath.Join(root, ".rewind-cleanup-snapshots", item.String(), "source.mp4"))
	if err != nil || string(data) != "recoverable" {
		t.Fatalf("pinned source lost: %q %v", data, err)
	}
	var state string
	var count int
	if err := dbc.QueryRow(ctx, `SELECT state,(SELECT count(*) FROM videos WHERE id=$2) FROM storage_cleanup_items WHERE id=$1`, item, video).Scan(&state, &count); err != nil {
		t.Fatal(err)
	}
	if state != "quarantined" || count != 1 {
		t.Fatalf("state=%q video count=%d", state, count)
	}
}

func TestPrepareDeletionRecordsIntentBeforeSnapshot(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source.mp4"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'fixture')`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanDelete(ctx, dbc, Video, video, root)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := prepareDeletion(ctx, dbc, plan, video, "test", false)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.release(ctx)
	item, ok := prepared.items[video]
	if !ok {
		t.Fatal("preparation omitted video")
	}
	var state string
	var ready bool
	if err := dbc.QueryRow(ctx, `SELECT d.status,i.snapshot_ready FROM storage_deletions d JOIN storage_cleanup_items i ON i.deletion_id=d.id WHERE i.id=$1`, item).Scan(&state, &ready); err != nil {
		t.Fatal(err)
	}
	if state != "preparing" || !ready {
		t.Fatalf("preparation state=%q ready=%v", state, ready)
	}
	if _, err := os.Stat(filepath.Join(root, ".rewind-cleanup-snapshots", item.String(), "source.mp4")); err != nil {
		t.Fatalf("source snapshot not pinned: %v", err)
	}
	var deleted *time.Time
	if err := dbc.QueryRow(ctx, `SELECT deleted_at FROM videos WHERE id=$1`, video).Scan(&deleted); err != nil || deleted != nil {
		t.Fatalf("preparation soft-deleted video: %v %v", deleted, err)
	}
}

func TestScheduledCleanupEndToEnd(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source.mp4"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'fixture')`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanDelete(ctx, dbc, Video, video, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := Execute(ctx, dbc, plan, "test", false, time.Nanosecond, false); err != nil {
		t.Fatal(err)
	}
	if plan.DeletionID == "" {
		t.Fatal("deletion has no audit id")
	}
	if _, err := PurgeDue(ctx, dbc, time.Now().Add(time.Second), root); err != nil {
		t.Fatal(err)
	}
	var status string
	var count int
	if err := dbc.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM videos WHERE id=$2) FROM storage_deletions WHERE id=$1`, plan.DeletionID, video).Scan(&status, &count); err != nil {
		t.Fatal(err)
	}
	if status != "purged" || count != 0 {
		t.Fatalf("status=%q video count=%d", status, count)
	}
	if _, err := os.Lstat(filepath.Join(dir, "source.mp4")); !os.IsNotExist(err) {
		t.Fatalf("fixture source remains: %v", err)
	}
}

func TestScheduledMediaReleasePreservesLibraryAndProtectsClaim(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source.mp4")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$3,decode('00','hex'))`, user, user.String(), user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,video_path,file_size) VALUES($1,$2,$3,'fixture',$4,7)`, video, video.String(), user, path); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanDelete(ctx, dbc, Video, video, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := execute(ctx, dbc, plan, "test", false, time.Nanosecond, true, false); err != nil {
		t.Fatal(err)
	}
	var item uuid.UUID
	if err := dbc.QueryRow(ctx, `SELECT id FROM storage_cleanup_items WHERE deletion_id=$1`, plan.DeletionID).Scan(&item); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE videos SET video_path=NULL WHERE id=$1`, video); err == nil {
		t.Fatal("an ordinary writer changed the claimed media path")
	}
	if _, err := dbc.Exec(ctx, `UPDATE videos SET media='metadata' WHERE id=$1`, video); err == nil {
		t.Fatal("an ordinary writer changed the claimed media state")
	}
	if _, err := dbc.Exec(ctx, `UPDATE videos SET storage_purge_claimed_at=NULL WHERE id=$1`, video); err == nil {
		t.Fatal("an ordinary writer cleared the cleanup claim")
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,document) VALUES($1,$2,$3::jsonb)`, uuid.New(), user, fmt.Sprintf(`{"segments":[{"video_id":%q}]}`, video)); err == nil {
		t.Fatal("project referenced media claimed for release")
	}
	if err := RunPreparedCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var media, status string
	var videoPath *string
	var deleted, claimed *time.Time
	if err := dbc.QueryRow(ctx, `SELECT v.media,v.video_path,v.deleted_at,v.storage_purge_claimed_at,d.status FROM videos v JOIN storage_deletions d ON d.id=$2 WHERE v.id=$1`, video, plan.DeletionID).Scan(&media, &videoPath, &deleted, &claimed, &status); err != nil {
		t.Fatal(err)
	}
	if media != "metadata" || videoPath != nil || deleted != nil || claimed != nil || status != "released" {
		t.Fatalf("media=%q path=%v deleted=%v claimed=%v status=%q", media, videoPath, deleted, claimed, status)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("source remains after release: %v", err)
	}
}

func TestMediaReleaseRetriesAfterDatabaseFailure(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source.mp4")
	if err := os.WriteFile(path, []byte("recoverable"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,video_path) VALUES($1,$2,$3,'fixture',$4)`, video, video.String(), user, path); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanDelete(ctx, dbc, Video, video, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := execute(ctx, dbc, plan, "test", false, time.Nanosecond, true, false); err != nil {
		t.Fatal(err)
	}
	var item uuid.UUID
	if err := dbc.QueryRow(ctx, `SELECT id FROM storage_cleanup_items WHERE deletion_id=$1`, plan.DeletionID).Scan(&item); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `CREATE FUNCTION fail_fixture_release() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.media='metadata' THEN RAISE EXCEPTION 'fixture failure'; END IF; RETURN NEW; END $$;
CREATE TRIGGER fail_fixture_release BEFORE UPDATE OF media ON videos FOR EACH ROW EXECUTE FUNCTION fail_fixture_release()`); err != nil {
		t.Fatal(err)
	}
	if err := RunPreparedCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err == nil {
		t.Fatal("expected simulated database failure")
	}
	data, err := os.ReadFile(filepath.Join(root, ".rewind-cleanup-snapshots", item.String(), "source.mp4"))
	if err != nil || string(data) != "recoverable" {
		t.Fatalf("pinned media lost: %q, %v", data, err)
	}
	var media, state string
	if err := dbc.QueryRow(ctx, `SELECT v.media,i.state FROM videos v JOIN storage_cleanup_items i ON i.video_id=v.id WHERE i.id=$1`, item).Scan(&media, &state); err != nil || media != "file" || state != "quarantined" {
		t.Fatalf("after failure media=%q state=%q err=%v", media, state, err)
	}
	if _, err := dbc.Exec(ctx, `DROP TRIGGER fail_fixture_release ON videos; DROP FUNCTION fail_fixture_release()`); err != nil {
		t.Fatal(err)
	}
	if err := RunPreparedCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("retry release: %v", err)
	}
	if err := dbc.QueryRow(ctx, `SELECT v.media,i.state FROM videos v JOIN storage_cleanup_items i ON i.video_id=v.id WHERE i.id=$1`, item).Scan(&media, &state); err != nil || media != "metadata" || state != "complete" {
		t.Fatalf("after retry media=%q state=%q err=%v", media, state, err)
	}
}

func TestMediaReleaseRejectsExternalSource(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	external := filepath.Join(t.TempDir(), "external.mp4")
	if err := os.WriteFile(external, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,video_path) VALUES($1,$2,$3,'fixture',$4)`, video, video.String(), user, external); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanDelete(ctx, dbc, Video, video, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := execute(ctx, dbc, plan, "test", false, time.Nanosecond, true, false); err == nil {
		t.Fatal("accepted a source outside the managed video directory")
	}
	data, err := os.ReadFile(external)
	if err != nil || string(data) != "keep" {
		t.Fatalf("external source changed: %q, %v", data, err)
	}
}

func TestMediaReleaseRejectsRecreatedSourceDirectory(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source.mp4")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,video_path) VALUES($1,$2,$3,'fixture',$4)`, video, video.String(), user, path); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanDelete(ctx, dbc, Video, video, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := execute(ctx, dbc, plan, "test", false, time.Nanosecond, true, false); err != nil {
		t.Fatal(err)
	}
	var item uuid.UUID
	if err := dbc.QueryRow(ctx, `SELECT id FROM storage_cleanup_items WHERE deletion_id=$1`, plan.DeletionID).Scan(&item); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	quarantine, err := cleanupDirectory(root, video, item)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE storage_cleanup_items SET state='quarantined',quarantine_path=$2 WHERE id=$1`, item, quarantine); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RunPreparedCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err == nil {
		t.Fatal("cleanup accepted a recreated source directory")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "replacement" {
		t.Fatalf("replacement lost: %q %v", data, err)
	}
	data, err = os.ReadFile(filepath.Join(root, ".rewind-cleanup-snapshots", item.String(), "source.mp4"))
	if err != nil || string(data) != "original" {
		t.Fatalf("original snapshot lost: %q %v", data, err)
	}
}

func TestCleanupPreservesArchivedClipExport(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user, clip, export := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	root := t.TempDir()
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$3,decode('00','hex'))`, user, user.String(), user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'fixture')`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,archived_at) VALUES($1,$2,0,1,1,$3,now())`, clip, video, user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO clip_exports(id,clip_id,created_by,file_path,status) VALUES($1,$2,$3,'/exports/clips/fixture.mp4','ready')`, export, clip, user); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanDelete(ctx, dbc, Video, video, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Blockers) == 0 || plan.Blockers[0].Kind != "export_job" {
		t.Fatalf("finished clip export not protected: %+v", plan.Blockers)
	}
	if err := Execute(ctx, dbc, plan, "test", true, time.Nanosecond, false); err == nil {
		t.Fatal("cleanup accepted an untracked clip export")
	}
}

func TestScheduledChannelCleanupEndToEnd(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	user, channel, first, second := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	root := t.TempDir()
	if _, err := dbc.Exec(ctx, `INSERT INTO channels(id,platform,identity_key) VALUES($1,'fixture',$2)`, channel, channel.String()); err != nil {
		t.Fatal(err)
	}
	for _, video := range []uuid.UUID{first, second} {
		dir := filepath.Join(root, video.String())
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "source.mp4"), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,channel_row_id) VALUES($1,$2,$3,'fixture',$4)`, video, video.String(), user, channel); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := PlanDelete(ctx, dbc, Channel, channel, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := Execute(ctx, dbc, plan, "test", false, time.Nanosecond, false); err != nil {
		t.Fatal(err)
	}
	if _, err := PurgeDue(ctx, dbc, time.Now().Add(time.Second), root); err != nil {
		t.Fatal(err)
	}
	var status string
	var count int
	if err := dbc.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM videos WHERE channel_row_id=$2) FROM storage_deletions WHERE id=$1`, plan.DeletionID, channel).Scan(&status, &count); err != nil {
		t.Fatal(err)
	}
	if status != "purged" || count != 0 {
		t.Fatalf("channel status=%q videos=%d", status, count)
	}
	for _, video := range []uuid.UUID{first, second} {
		if _, err := os.Lstat(filepath.Join(root, video.String(), "source.mp4")); !os.IsNotExist(err) {
			t.Fatalf("fixture file remains: %v", err)
		}
	}
}

func TestLegacyUnpreparedCleanupIsBlocked(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user, deletion := uuid.New(), uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source.mp4")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,deleted_at,purge_after) VALUES($1,$2,$3,'fixture',now()-interval '2 hours',now()-interval '1 hour')`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO storage_deletions(id,target_kind,target_id,actor,dry_run,force,status) VALUES($1,'video',$2,'test',false,false,'pending')`, deletion, video); err != nil {
		t.Fatal(err)
	}
	if _, err := PurgeDue(ctx, dbc, time.Now().Add(time.Second), root); err == nil {
		t.Fatal("legacy cleanup should report that its snapshot is missing")
	}
	var status string
	if err := dbc.QueryRow(ctx, `SELECT status FROM storage_deletions WHERE id=$1`, deletion).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "blocked" {
		t.Fatalf("legacy deletion status=%q", status)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "keep" {
		t.Fatalf("legacy file=%q err=%v", data, err)
	}
	if err := Restore(ctx, dbc, Video, video); err != nil {
		t.Fatalf("restore blocked legacy deletion: %v", err)
	}
	plan, err := PlanDelete(ctx, dbc, Video, video, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := Execute(ctx, dbc, plan, "test", false, time.Nanosecond, false); err != nil {
		t.Fatalf("reschedule legacy deletion: %v", err)
	}
	if _, err := PurgeDue(ctx, dbc, time.Now().Add(time.Second), root); err != nil {
		t.Fatalf("purge rescheduled deletion: %v", err)
	}
	if err := dbc.QueryRow(ctx, `SELECT status FROM storage_deletions WHERE id=$1`, plan.DeletionID).Scan(&status); err != nil || status != "purged" {
		t.Fatalf("rescheduled status=%q err=%v", status, err)
	}
}

func TestRestoredCleanupReleasesSnapshot(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source.mp4")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'fixture')`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanDelete(ctx, dbc, Video, video, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := Execute(ctx, dbc, plan, "test", false, time.Hour, false); err != nil {
		t.Fatal(err)
	}
	var item uuid.UUID
	if err := dbc.QueryRow(ctx, `SELECT id FROM storage_cleanup_items WHERE deletion_id=$1`, plan.DeletionID).Scan(&item); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, dbc, Video, video); err != nil {
		t.Fatal(err)
	}
	if _, err := PurgeDue(ctx, dbc, time.Now(), root); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "keep" {
		t.Fatalf("restored media=%q %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".rewind-cleanup-snapshots", item.String())); !os.IsNotExist(err) {
		t.Fatalf("snapshot remains: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, ".rewind-cleanup-"+item.String())); !os.IsNotExist(err) {
		t.Fatalf("marker remains: %v", err)
	}
}

func TestInterruptedPreparationReleasesTrackedSnapshot(t *testing.T) {
	dbc, ctx := cleanupTestDB(t)
	video, user := uuid.New(), uuid.New()
	root := t.TempDir()
	dir := filepath.Join(root, video.String())
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "source.mp4")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'fixture')`, video, video.String(), user); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanDelete(ctx, dbc, Video, video, root)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := prepareDeletion(ctx, dbc, plan, video, "test", false)
	if err != nil {
		t.Fatal(err)
	}
	item := prepared.items[video]
	prepared.release(ctx) // Simulate the preparing process exiting before commit.
	if _, err := PurgeDue(ctx, dbc, time.Now(), root); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "keep" {
		t.Fatalf("source=%q err=%v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".rewind-cleanup-snapshots", item.String())); !os.IsNotExist(err) {
		t.Fatalf("snapshot remains: %v", err)
	}
	var state string
	if err := dbc.QueryRow(ctx, `SELECT status FROM storage_deletions WHERE id=$1`, prepared.deletionID).Scan(&state); err != nil || state != "preparation_failed_cleaned" {
		t.Fatalf("preparation state=%q err=%v", state, err)
	}
}
