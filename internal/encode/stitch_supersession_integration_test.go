//go:build integration

package encode

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestStitchExportSupersessionKeepsNewestRevision(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dbc, pool := openEncodeIntegrationDB(t, ctx)
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, owner, owner.String(), owner.String()+"@supersession-test"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	projectA := createSupersessionProject(t, ctx, pool, owner)
	older := createSupersessionJob(t, ctx, pool, owner, projectA, 4, "same-settings", filepath.Join(root, "old.mp4"))
	newer := createSupersessionJob(t, ctx, pool, owner, projectA, 5, "same-settings", filepath.Join(root, "new.mp4"))
	other := createSupersessionJob(t, ctx, pool, owner, projectA, 6, "different-settings", filepath.Join(root, "different.mp4"))
	for _, path := range []string{filepath.Join(root, "old.mp4"), filepath.Join(root, "new.mp4"), filepath.Join(root, "different.mp4")} {
		if err := os.WriteFile(path, []byte("derived export"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "new.youtube.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	posterDir := filepath.Join(root, "stitch")
	if err := os.MkdirAll(posterDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(posterDir, newer.String()+".poster.png"), []byte("poster"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Finish the newer revision first, then complete the older worker late.
	if err := finishForSupersessionTest(ctx, dbc, newer, root); err != nil {
		t.Fatal(err)
	}
	if err := finishForSupersessionTest(ctx, dbc, older, root); err != nil {
		t.Fatal(err)
	}
	if err := finishForSupersessionTest(ctx, dbc, other, root); err != nil {
		t.Fatal(err)
	}
	var canonical, superseded, distinct int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER(WHERE superseded_at IS NULL), count(*) FILTER(WHERE superseded_at IS NOT NULL), count(DISTINCT output_settings_hash) FROM stitch_jobs WHERE project_id=$1 AND status='ready'`, projectA).Scan(&canonical, &superseded, &distinct); err != nil {
		t.Fatal(err)
	}
	if canonical != 1 || superseded != 2 || distinct != 2 {
		t.Fatalf("canonical=%d superseded=%d settings=%d", canonical, superseded, distinct)
	}
	retired, err := stitch.NewStore(dbc).GetRenderJob(ctx, owner, older)
	if err != nil || !retired.Superseded || retired.AssetURL != "" {
		t.Fatalf("retired export status=%+v err=%v", retired, err)
	}
	if _, err := os.Stat(filepath.Join(root, "old.mp4")); !os.IsNotExist(err) {
		t.Fatalf("older derived output should be retired, stat error=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "new.mp4")); !os.IsNotExist(err) {
		t.Fatalf("previous revision should be retired, stat error=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "different.mp4")); err != nil {
		t.Fatalf("newest revision should remain: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "new.youtube.json")); !os.IsNotExist(err) {
		t.Fatalf("retired export sidecar should be removed, stat error=%v", err)
	}
	if _, err := os.Stat(filepath.Join(posterDir, newer.String()+".poster.png")); !os.IsNotExist(err) {
		t.Fatalf("retired export poster should be removed, stat error=%v", err)
	}

	projectB := createSupersessionProject(t, ctx, pool, owner)
	outside := filepath.Join(t.TempDir(), "outside.mp4")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	invalidOld := createSupersessionJob(t, ctx, pool, owner, projectB, 1, "path-settings", outside)
	validNew := createSupersessionJob(t, ctx, pool, owner, projectB, 2, "path-settings", filepath.Join(root, "valid.mp4"))
	if err := os.WriteFile(filepath.Join(root, "valid.mp4"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := finishForSupersessionTest(ctx, dbc, validNew, root); err != nil {
		t.Fatal(err)
	}
	if err := finishForSupersessionTest(ctx, dbc, invalidOld, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside-root file must be retained: %v", err)
	}

	// A failed YouTube attempt needs its source for explicit retry; an uploaded
	// history row alone does not need to pin the local file forever.
	projectE := createSupersessionProject(t, ctx, pool, owner)
	uploadOldPath, uploadNewPath := filepath.Join(root, "upload-old.mp4"), filepath.Join(root, "upload-new.mp4")
	for _, path := range []string{uploadOldPath, uploadNewPath} {
		if err := os.WriteFile(path, []byte("upload fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	uploadOld := createSupersessionJob(t, ctx, pool, owner, projectE, 1, "upload-settings", uploadOldPath)
	uploadNew := createSupersessionJob(t, ctx, pool, owner, projectE, 2, "upload-settings", uploadNewPath)
	if _, err := pool.Exec(ctx, `INSERT INTO youtube_uploads(export_kind,export_id,project_id,status,file_size_bytes,file_modified_at_ns) VALUES('stitch',$1,$2,'failed',14,0)`, uploadOld, projectE); err != nil {
		t.Fatal(err)
	}
	if err := finishForSupersessionTest(ctx, dbc, uploadNew, root); err != nil {
		t.Fatal(err)
	}
	if err := finishForSupersessionTest(ctx, dbc, uploadOld, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(uploadOldPath); !os.IsNotExist(err) {
		t.Fatalf("superseded failed-upload file should be retired: %v", err)
	}
	var failedUploadStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM youtube_uploads WHERE export_kind='stitch' AND export_id=$1`, uploadOld).Scan(&failedUploadStatus); err != nil || failedUploadStatus != "failed" {
		t.Fatalf("failed upload history changed status=%q err=%v", failedUploadStatus, err)
	}

	projectG := createSupersessionProject(t, ctx, pool, owner)
	completeOldPath, completeNewPath := filepath.Join(root, "uploaded-old.mp4"), filepath.Join(root, "uploaded-new.mp4")
	for _, path := range []string{completeOldPath, completeNewPath} {
		if err := os.WriteFile(path, []byte("uploaded fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	completeOld := createSupersessionJob(t, ctx, pool, owner, projectG, 1, "uploaded-settings", completeOldPath)
	completeNew := createSupersessionJob(t, ctx, pool, owner, projectG, 2, "uploaded-settings", completeNewPath)
	if _, err := pool.Exec(ctx, `INSERT INTO youtube_uploads(export_kind,export_id,project_id,status,youtube_video_id,uploaded_at,processing_status,file_size_bytes,file_modified_at_ns) VALUES('stitch',$1,$2,'uploaded','video-fixture',NOW(),'succeeded',16,0)`, completeOld, projectG); err != nil {
		t.Fatal(err)
	}
	if err := finishForSupersessionTest(ctx, dbc, completeNew, root); err != nil {
		t.Fatal(err)
	}
	if err := finishForSupersessionTest(ctx, dbc, completeOld, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(completeOldPath); !os.IsNotExist(err) {
		t.Fatalf("uploaded history row unnecessarily pinned local file: %v", err)
	}

	projectF := createSupersessionProject(t, ctx, pool, owner)
	oldFailurePath := filepath.Join(root, "commit-failure-old.mp4")
	newFailurePath := filepath.Join(root, "commit-failure-new.mp4")
	for _, path := range []string{oldFailurePath, newFailurePath} {
		if err := os.WriteFile(path, []byte("commit fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldFailure := createSupersessionJob(t, ctx, pool, owner, projectF, 1, "commit-settings", oldFailurePath)
	newFailure := createSupersessionJob(t, ctx, pool, owner, projectF, 2, "commit-settings", newFailurePath)
	if _, err := pool.Exec(ctx, `CREATE FUNCTION fail_stitch_ready_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.title='commit-failure-trigger' AND NEW.status='ready' THEN RAISE EXCEPTION 'forced deferred commit failure'; END IF; RETURN NEW; END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `CREATE CONSTRAINT TRIGGER fail_stitch_ready_commit AFTER UPDATE ON stitch_jobs DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_stitch_ready_commit()`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE stitch_jobs SET title='commit-failure-trigger' WHERE id=$1`, newFailure); err != nil {
		t.Fatal(err)
	}
	if err := finishForSupersessionTest(ctx, dbc, newFailure, root); err == nil {
		t.Fatal("expected deferred commit to fail")
	}
	if _, err := os.Stat(oldFailurePath); err != nil {
		t.Fatalf("failed supersession transaction deleted prior ready file: %v", err)
	}
	var oldSuperseded bool
	if err := pool.QueryRow(ctx, `SELECT superseded_at IS NOT NULL FROM stitch_jobs WHERE id=$1`, oldFailure).Scan(&oldSuperseded); err != nil || oldSuperseded {
		t.Fatalf("failed transaction persisted supersession=%t err=%v", oldSuperseded, err)
	}

	projectC := createSupersessionProject(t, ctx, pool, owner)
	nestedOldPath := filepath.Join(root, "nested-old.mp4")
	nestedNewPath := filepath.Join(root, "nested-new.mp4")
	if err := os.WriteFile(nestedOldPath, []byte("old referenced"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedNewPath, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	nestedOld := createSupersessionJob(t, ctx, pool, owner, projectC, 1, "nested-settings", nestedOldPath)
	nestedNew := createSupersessionJob(t, ctx, pool, owner, projectC, 2, "nested-settings", nestedNewPath)
	if _, err := pool.Exec(ctx, `UPDATE stitch_projects SET document=jsonb_build_object('segments',jsonb_build_array(jsonb_build_object('export_job_id',$1::text))) WHERE id=$2`, nestedOld, projectB); err != nil {
		t.Fatal(err)
	}
	if err := finishForSupersessionTest(ctx, dbc, nestedNew, root); err != nil {
		t.Fatal(err)
	}
	if err := finishForSupersessionTest(ctx, dbc, nestedOld, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(nestedOldPath); err != nil {
		t.Fatalf("nested referenced output must be retained: %v", err)
	}

	// A later completion must not erase an explicit instruction to keep
	// a prior file whose censor timing changed.
	if _, err := pool.Exec(ctx, "UPDATE stitch_jobs SET retention_reason=$2,superseded_at=now() WHERE id=$1", nestedNew, stitch.CensorTimingKeepsExport); err != nil {
		t.Fatal(err)
	}
	next := createSupersessionJob(t, ctx, pool, owner, projectC, 3, "nested-settings", filepath.Join(root, "next.mp4"))
	if err := finishForSupersessionTest(ctx, dbc, next, root); err != nil {
		t.Fatal(err)
	}
	cleanupPendingSupersededExports(ctx, dbc, root)
	if _, err := os.Stat(nestedNewPath); err != nil {
		t.Fatalf("timing-protected export was removed: %v", err)
	}

	protected := createSupersessionProject(t, ctx, pool, owner)
	keepPath := filepath.Join(root, "unavailable.mp4")
	if err := os.WriteFile(keepPath, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	keep := createSupersessionJob(t, ctx, pool, owner, protected, 1, "keep", keepPath)
	if err := finishForSupersessionTest(ctx, dbc, keep, root); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE stitch_jobs SET retention_reason='YouTube unavailable; hold for review' WHERE id=$1", keep); err != nil {
		t.Fatal(err)
	}
	replacement := createSupersessionJob(t, ctx, pool, owner, protected, 2, "keep", filepath.Join(root, "replacement.mp4"))
	if err := finishForSupersessionTest(ctx, dbc, replacement, root); err != nil {
		t.Fatal(err)
	}
	cleanupPendingSupersededExports(ctx, dbc, root)
	if _, err := os.Stat(keepPath); err != nil {
		t.Fatalf("unavailable upload removed on rerender: %v", err)
	}

	projectD := createSupersessionProject(t, ctx, pool, owner)
	concurrentOldPath := filepath.Join(root, "concurrent-old.mp4")
	concurrentNewPath := filepath.Join(root, "concurrent-new.mp4")
	if err := os.WriteFile(concurrentOldPath, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(concurrentNewPath, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	concurrentOld := createSupersessionJob(t, ctx, pool, owner, projectD, 7, "concurrent-settings", concurrentOldPath)
	concurrentNew := createSupersessionJob(t, ctx, pool, owner, projectD, 8, "concurrent-settings", concurrentNewPath)
	start := make(chan struct{})
	errCh := make(chan error, 2)
	for _, id := range []pgtype.UUID{concurrentOld, concurrentNew} {
		go func(id pgtype.UUID) { <-start; errCh <- finishForSupersessionTest(ctx, dbc, id, root) }(id)
	}
	close(start)
	for range 2 {
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}
	var concurrentCanonical int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM stitch_jobs WHERE project_id=$1 AND status='ready' AND superseded_at IS NULL`, projectD).Scan(&concurrentCanonical); err != nil {
		t.Fatal(err)
	}
	if concurrentCanonical != 1 {
		t.Fatalf("concurrent canonical rows=%d, want 1", concurrentCanonical)
	}
}

func createSupersessionProject(t *testing.T, ctx context.Context, pool *pgxpool.Pool, owner pgtype.UUID) pgtype.UUID {
	t.Helper()
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	_, err := pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,segments,global_filters,document,document_version,revision,editor_enabled) VALUES($1,$2,'supersession','[]','[]','{}',1,0,true)`, id, owner)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func createSupersessionJob(t *testing.T, ctx context.Context, pool *pgxpool.Pool, owner, project pgtype.UUID, revision int64, settings, path string) pgtype.UUID {
	t.Helper()
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	_, err := pool.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,title,project_id,render_kind,project_revision,output_settings_hash,status,file_path) VALUES($1,$2,'supersession',$3,'export',$4,$5,'processing',$6)`, id, owner, project, revision, settings, path)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func finishForSupersessionTest(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID, exportsDir string) error {
	var path string
	if err := dbc.QueryRow(ctx, `SELECT file_path FROM stitch_jobs WHERE id=$1`, id).Scan(&path); err != nil {
		return err
	}
	return finishStitchReadyDeduplicated(ctx, dbc, &db.FinishStitchJobReadyParams{ID: id, FilePath: path, SizeBytes: 4}, exportsDir)
}
