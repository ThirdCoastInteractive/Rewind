//go:build integration

package download

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
)

const downloadCancelTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func TestDownloadCancellationDurableStopsWorkerAndRemovesOnlyOwnedSpool(t *testing.T) {
	ctx := context.Background()
	dbc, owner, other := downloadCancelTestDB(t, ctx)
	q := dbc.Queries(ctx)
	jobID := insertCancelTestJob(t, ctx, dbc, owner, "processing")
	spool := t.TempDir()
	t.Setenv("SPOOL_DIR", spool)
	owned := filepath.Join(spool, "downloads", jobID.String())
	shared := filepath.Join(spool, "segments", owner.String())
	outside := filepath.Join(spool, "archive")
	for _, dir := range []string{owned, shared, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	partial := filepath.Join(owned, "video.mp4.part")
	archiveSentinel := filepath.Join(outside, "must-remain.mp4")
	segmentSentinel := filepath.Join(shared, "must-remain.ts")
	for _, path := range []string{partial, archiveSentinel, segmentSentinel} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	workerCtx, workerCancel := context.WithCancel(ctx)
	workerDone := make(chan error, 1)
	go func() {
		workerDone <- runWithDownloadCancellation(workerCtx, q, jobID, func(jobCtx context.Context) error {
			<-jobCtx.Done() // fake process remains alive until durable cancellation is observed
			return jobCtx.Err()
		})
	}()

	if _, err := CancelJob(ctx, q, jobID, other, false); !errors.Is(err, ErrDownloadJobForbidden) {
		t.Fatalf("non-owner cancel error=%v", err)
	}
	transitioned, err := CancelJob(ctx, q, jobID, owner, false)
	if err != nil || !transitioned {
		t.Fatalf("owner cancellation transitioned=%t err=%v", transitioned, err)
	}
	events.Default.Notify("download_job_cancelled") // stand-in for the DB LISTEN fanout
	select {
	case err := <-workerDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("fake worker result=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not observe cancellation")
	}
	workerCancel()
	if err := removeDownloadJobSpool(spool, jobID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(partial); !os.IsNotExist(err) {
		t.Fatalf("partial spool remains: %v", err)
	}
	for _, path := range []string{archiveSentinel, segmentSentinel} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("non-job content was removed: %s: %v", path, err)
		}
	}
	if err := markDownloadSucceeded(ctx, q, &db.MarkDownloadJobSucceededParams{ID: jobID}); !errors.Is(err, ErrDownloadCancelled) {
		t.Fatalf("success finalizer after cancel=%v", err)
	}
	message := "late process error"
	if rows, err := q.MarkDownloadJobFailed(ctx, &db.MarkDownloadJobFailedParams{ID: jobID, LastError: &message}); err != nil || rows != 0 {
		t.Fatalf("late failure overwrote cancellation: rows=%d err=%v", rows, err)
	}
	job, err := q.GetDownloadJobByID(ctx, jobID)
	if err != nil || job.Status != db.JobStatusCancelled {
		t.Fatalf("cancelled state=%v err=%v", job, err)
	}
	if err := q.RetryDownloadJob(ctx, jobID); err != nil {
		t.Fatal(err)
	}
	job, err = q.GetDownloadJobByID(ctx, jobID)
	if err != nil || job.Status != db.JobStatusCancelled {
		t.Fatalf("explicit retry revived cancelled job: row=%v err=%v", job, err)
	}

	queued := insertCancelTestJob(t, ctx, dbc, owner, "queued")
	queuedPartial := filepath.Join(spool, "downloads", queued.String(), "partial.part")
	if err := os.MkdirAll(filepath.Dir(queuedPartial), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(queuedPartial, []byte("queued partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if transitioned, err := CancelJob(ctx, q, queued, owner, false); err != nil || !transitioned {
		t.Fatalf("queued cancellation transitioned=%t err=%v", transitioned, err)
	}
	if _, err := os.Stat(queuedPartial); !os.IsNotExist(err) {
		t.Fatalf("queued partial was not cleaned immediately: %v", err)
	}
	if _, err := q.DequeueDownloadJob(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("cancelled job was requeued/claimed: %v", err)
	}

	dead := insertCancelTestJob(t, ctx, dbc, owner, "cancelled")
	deadDir := filepath.Join(spool, "downloads", dead.String())
	if err := os.MkdirAll(deadDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deadDir, "partial.part"), []byte("dead writer"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadPID := int64(2147483647)
	if _, err := dbc.Exec(ctx, `UPDATE download_jobs SET cancelled_worker_active=true, cancelled_cleanup_at=NULL, process_pid=$2 WHERE id=$1`, dead, deadPID); err != nil {
		t.Fatal(err)
	}
	cleanupCancelledDownloadSpools(ctx, q, spool)
	deadRow, err := q.GetDownloadJobByID(ctx, dead)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(deadDir); err != nil {
			t.Fatalf("conservative Windows PID check removed spool: %v", err)
		}
		if deadRow.CancelledCleanupAt.Valid || deadRow.LastError == nil || !strings.Contains(*deadRow.LastError, "retained") {
			t.Fatalf("unknown Windows PID should be visibly retained: row=%v", deadRow)
		}
	} else {
		if _, err := os.Stat(deadDir); !os.IsNotExist(err) {
			t.Fatalf("dead writer spool retained: %v", err)
		}
		if !deadRow.CancelledCleanupAt.Valid {
			t.Fatalf("dead writer cleanup marker=%v", deadRow.CancelledCleanupAt)
		}
	}

	live := insertCancelTestJob(t, ctx, dbc, owner, "cancelled")
	liveDir := filepath.Join(spool, "downloads", live.String())
	if err := os.MkdirAll(liveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(liveDir, "partial.part"), []byte("live writer"), 0o600); err != nil {
		t.Fatal(err)
	}
	livePID := int64(os.Getpid())
	if _, err := dbc.Exec(ctx, `UPDATE download_jobs SET cancelled_worker_active=true, cancelled_cleanup_at=NULL, process_pid=$2 WHERE id=$1`, live, livePID); err != nil {
		t.Fatal(err)
	}
	cleanupCancelledDownloadSpools(ctx, q, spool)
	if _, err := os.Stat(liveDir); err != nil {
		t.Fatalf("live writer spool was removed: %v", err)
	}
	liveRow, err := q.GetDownloadJobByID(ctx, live)
	if err != nil || liveRow.CancelledCleanupAt.Valid || liveRow.LastError == nil || !strings.Contains(*liveRow.LastError, "retained") {
		t.Fatalf("live writer should have visible retained reason: row=%v err=%v", liveRow, err)
	}
}

func insertCancelTestJob(t *testing.T, ctx context.Context, dbc *db.DatabaseConnection, owner pgtype.UUID, status string) pgtype.UUID {
	t.Helper()
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, "INSERT INTO download_jobs(id,url,archived_by,status) VALUES($1,$2,$3,$4)", id, "cancel-test:"+id.String(), owner, status); err != nil {
		t.Fatal(err)
	}
	return id
}

func downloadCancelTestDB(t *testing.T, ctx context.Context) (*db.DatabaseConnection, pgtype.UUID, pgtype.UUID) {
	t.Helper()
	adminConfig, err := pgxpool.ParseConfig(downloadCancelTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminConfig)
	if err != nil {
		t.Fatal(err)
	}
	schema := "download_cancel_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE SCHEMA \""+schema+"\""); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(downloadCancelTestDSN)
	if err != nil {
		admin.Close()
		t.Fatal(err)
	}
	var extensionSchemas string
	if err = admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname), ','), '') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&extensionSchemas); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = `"` + schema + `",` + strings.Trim(extensionSchemas, ",") + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		admin.Close()
		t.Fatal(err)
	}
	goose.SetTableName(`"` + schema + `".goose_db_version`)
	dbc := &db.DatabaseConnection{Pool: pool}
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	if err != nil {
		pool.Close()
		_, _ = admin.Exec(ctx, `DROP SCHEMA "`+schema+`" CASCADE`)
		admin.Close()
		t.Fatal(err)
	}
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	other := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	for _, id := range []pgtype.UUID{owner, other} {
		if _, err := pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", id, id.String(), id.String()+"@test"); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), `DROP SCHEMA "`+schema+`" CASCADE`)
		admin.Close()
	})
	return dbc, owner, other
}
