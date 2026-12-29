//go:build integration

package exportq

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"thirdcoast.systems/rewind/internal/db"
)

const exportQueueTestDSN = "postgres://rewind_test:disposable-test-only@127.0.0.1:15439/rewind_test?sslmode=disable"

func exportQueueDB(t *testing.T, ctx context.Context) (*db.DatabaseConnection, pgtype.UUID, pgtype.UUID) {
	t.Helper()
	adminCfg, err := pgxpool.ParseConfig(exportQueueTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	schema := "exportq_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA \""+schema+"\""); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(exportQueueTestDSN)
	if err != nil {
		t.Fatal(err)
	}
	var ext string
	if err = admin.QueryRow(ctx, `SELECT COALESCE(string_agg(DISTINCT quote_ident(n.nspname),','),'') FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace`).Scan(&ext); err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + "," + strings.Trim(ext, ",") + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	goose.SetTableName(schema + ".goose_db_version")
	dbc := &db.DatabaseConnection{Pool: pool}
	err = dbc.Migrate(ctx)
	goose.SetTableName("goose_db_version")
	if err != nil {
		pool.Close()
		_, _ = admin.Exec(ctx, "DROP SCHEMA \""+schema+"\" CASCADE")
		admin.Close()
		t.Fatal(err)
	}
	owner := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = pool.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, owner, owner.String(), owner.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'Queue project','[]','[]')`, project, owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA \""+schema+"\" CASCADE")
		admin.Close()
	})
	return dbc, owner, project
}

func TestPostgresQueuePagingPriorityAndClaimOrder(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := exportQueueDB(t, ctx)
	svc := New(dbc.Pool, nil)
	actor := Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}
	ids := make([]pgtype.UUID, 0, 260)
	for i := 0; i < 260; i++ {
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		ids = append(ids, id)
		status := "queued"
		if i < 3 {
			status = "processing"
		} else if i >= 143 {
			status = "ready"
		}
		kind := "export"
		if i >= 3 && i < 43 {
			kind = "frame"
		}
		priority := 100
		if i >= 3 && i < 23 {
			priority = 10
		}
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,$4,$5,$6,$7,'[]','[]','{}')`, id, owner, project, fmt.Sprintf("job-%03d", i), status, priority, kind); err != nil {
			t.Fatal(err)
		}
	}
	cursor := ""
	seen := map[string]bool{}
	rows := []Job{}
	for i := 0; i < 20; i++ {
		page, err := svc.List(ctx, actor, ListOptions{PageSize: 19, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, job := range page.Jobs {
			if seen[job.ID] {
				t.Fatalf("duplicate %s", job.ID)
			}
			seen[job.ID] = true
			rows = append(rows, job)
		}
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	if len(rows) != 260 {
		t.Fatalf("list returned %d, want 260", len(rows))
	}
	for i := 0; i < 3; i++ {
		if rows[i].Status != "processing" {
			t.Fatalf("processing job not first: %+v", rows[i])
		}
	}
	for i := 3; i < 23; i++ {
		if rows[i].Priority != 10 {
			t.Fatalf("queued order priority at %d is %d", i, rows[i].Priority)
		}
	}
	frame := ids[3].String()
	out, err := svc.SetPriority(ctx, Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}, PriorityRequest{IDs: []string{frame}, Tier: "high"})
	if err != nil || out.Updated != 1 {
		t.Fatalf("frame priority result=%+v err=%v", out, err)
	}
	// Reordering a normal row to the top must make it the next SQL claim.
	target := ids[142]
	if _, err = svc.Reorder(ctx, actor, ReorderRequest{ID: target.String(), ToTop: true}); err != nil {
		t.Fatal(err)
	}
	lockedBy := "exportq-test"
	claimed, err := dbc.Queries(ctx).FindAndLockPendingStitchJob(ctx, &lockedBy)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != target {
		t.Fatalf("claim %s, want moved %s", claimed.ID, target)
	}
}

func TestPostgresPausedQueueCannotClaimUntilResumed(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := exportQueueDB(t, ctx)
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,'paused claim','queued','export','[]','[]','{}')`, id, owner, project); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE export_queue_control SET paused=true WHERE id=true`); err != nil {
		t.Fatal(err)
	}
	lockedBy := "pause-test"
	if job, err := dbc.Queries(ctx).FindAndLockPendingStitchJob(ctx, &lockedBy); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("claimed while paused: %+v err=%v", job, err)
	}
	if _, err := dbc.Exec(ctx, `UPDATE export_queue_control SET paused=false WHERE id=true`); err != nil {
		t.Fatal(err)
	}
	job, err := dbc.Queries(ctx).FindAndLockPendingStitchJob(ctx, &lockedBy)
	if err != nil || job.ID != id {
		t.Fatalf("claim after resume: %+v err=%v", job, err)
	}
}

func TestPostgresQueueOrientationFiltersAndBotAtomicity(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := exportQueueDB(t, ctx)
	svc := New(dbc.Pool, nil)
	actor := Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}
	fixtures := []struct {
		w, h   int
		aspect string
		want   string
	}{{1080, 1350, "", "portrait"}, {1920, 1080, "", "landscape"}, {1080, 1920, "", "9:16"}, {1920, 1080, "9:16", "9:16"}}
	counts := map[string]int{}
	for _, f := range fixtures {
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		snapshot := fmt.Sprintf(`{"width":%d,"height":%d,"aspect_ratio":%q}`, f.w, f.h, f.aspect)
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,'orientation','queued','export','[]','[]',$4::jsonb)`, id, owner, project, snapshot); err != nil {
			t.Fatal(err)
		}
		counts[f.want]++
		page, err := svc.List(ctx, actor, ListOptions{Orientation: f.want, PageSize: 200})
		if err != nil || len(page.Jobs) != counts[f.want] {
			t.Fatalf("%s filter jobs=%d want=%d err=%v", f.want, len(page.Jobs), counts[f.want], err)
		}
	}
	other := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, other, other.String(), other.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	foreign := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,'foreign','queued','frame','[]','[]','{}')`, foreign, other, project); err != nil {
		t.Fatal(err)
	}
	foreign2 := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,'foreign2','queued','frame','[]','[]','{}')`, foreign2, other, project); err != nil {
		t.Fatal(err)
	}
	own := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,'own','queued','frame','[]','[]','{}')`, own, owner, project); err != nil {
		t.Fatal(err)
	}
	if detail, err := svc.Detail(ctx, actor, own.String(), 10); err != nil || detail.Job.ID != own.String() || detail.Job.Kind != "frame" {
		t.Fatalf("frame detail job=%+v err=%v", detail.Job, err)
	}
	bot := Actor{Kind: "bot", ID: "token", UserID: owner.String()}
	_, cancelErr := svc.Cancel(ctx, bot, IDsRequest{IDs: []string{own.String(), foreign.String(), foreign2.String()}})
	var cancelForbidden *ForbiddenIDsError
	if !errors.As(cancelErr, &cancelForbidden) || len(cancelForbidden.IDs) != 2 {
		t.Fatalf("mixed cancel error=%v", cancelErr)
	}
	var ownStatus string
	if err := dbc.QueryRow(ctx, `SELECT status::text FROM stitch_jobs WHERE id=$1`, own).Scan(&ownStatus); err != nil || ownStatus != "queued" {
		t.Fatalf("mixed cancel was not atomic: status=%q err=%v", ownStatus, err)
	}
	_, err := svc.SetPriority(ctx, bot, PriorityRequest{IDs: []string{own.String(), foreign.String(), foreign2.String()}, Tier: "high"})
	var forbidden *ForbiddenIDsError
	if !errors.As(err, &forbidden) || len(forbidden.IDs) != 2 {
		t.Fatalf("mixed batch err=%v", err)
	}
	var p int
	if err := dbc.QueryRow(ctx, "SELECT priority FROM stitch_jobs WHERE id=$1", own).Scan(&p); err != nil {
		t.Fatal(err)
	}
	if p != 100 {
		t.Fatalf("forbidden mixed batch changed own job priority to %d", p)
	}
	_ = time.Now()
}

func TestPostgresQueueGroupedUndoConflictAndCursorInvalidation(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := exportQueueDB(t, ctx)
	svc := New(dbc.Pool, nil)
	actor := Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}
	ids := []pgtype.UUID{{Bytes: uuid.New(), Valid: true}, {Bytes: uuid.New(), Valid: true}, {Bytes: uuid.New(), Valid: true}}
	for i, id := range ids {
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,$4,'queued','export','[]','[]','{}')`, id, owner, project, fmt.Sprintf("undo-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	page, err := svc.List(ctx, actor, ListOptions{PageSize: 1})
	if err != nil || page.NextCursor == "" {
		t.Fatalf("cursor page=%+v err=%v", page, err)
	}
	var cur cursor
	if raw, e := base64.RawURLEncoding.DecodeString(page.NextCursor); e != nil || json.Unmarshal(raw, &cur) != nil {
		t.Fatalf("decode cursor err=%v", e)
	}
	if _, err = svc.Reorder(ctx, actor, ReorderRequest{ID: ids[2].String(), ToTop: true}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.List(ctx, actor, ListOptions{PageSize: 1, Cursor: page.NextCursor}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cursor survived another job crossing its anchor: %v", err)
	}
	if _, err = dbc.Exec(ctx, `UPDATE stitch_jobs SET queue_pos=100 WHERE id=$1`, cur.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.List(ctx, actor, ListOptions{PageSize: 1, Cursor: page.NextCursor}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("stale cursor err=%v", err)
	}
	idsReq := []string{ids[1].String(), ids[2].String()}
	res, err := svc.SetPriority(ctx, actor, PriorityRequest{IDs: idsReq, Tier: "high"})
	if err != nil || res.EventID == 0 {
		t.Fatalf("priority=%+v err=%v", res, err)
	}
	undone, err := svc.Undo(ctx, actor, res.EventID)
	if err != nil || undone.Updated != 2 {
		t.Fatalf("group undo=%+v err=%v", undone, err)
	}
	if _, err = svc.Undo(ctx, actor, res.EventID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("repeat undo err=%v", err)
	}
	res, err = svc.SetPriority(ctx, actor, PriorityRequest{IDs: []string{ids[1].String()}, Tier: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SetPriority(ctx, actor, PriorityRequest{IDs: []string{ids[1].String()}, Tier: "normal"}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Undo(ctx, actor, res.EventID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("conflicted undo err=%v", err)
	}
}

func TestPostgresReorderTopRebalancesAtFloatPrecisionBoundary(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := exportQueueDB(t, ctx)
	svc := New(dbc.Pool, nil)
	actor := Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}
	first, second, moved := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	large := 1e20
	next := math.Nextafter(large, math.Inf(1))
	for i, row := range []struct {
		id  pgtype.UUID
		pos float64
	}{{first, large}, {second, next}, {moved, 2e20}} {
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,queue_pos,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,$4,'queued',100,$5,'export','[]','[]','{}')`, row.id, owner, project, fmt.Sprintf("precision-%d", i), row.pos); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Reorder(ctx, actor, ReorderRequest{ID: moved.String(), ToTop: true}); err != nil {
		t.Fatal(err)
	}
	var movedPos, firstPos float64
	if err := dbc.QueryRow(ctx, `SELECT queue_pos FROM stitch_jobs WHERE id=$1`, moved).Scan(&movedPos); err != nil {
		t.Fatal(err)
	}
	if err := dbc.QueryRow(ctx, `SELECT queue_pos FROM stitch_jobs WHERE id=$1`, first).Scan(&firstPos); err != nil {
		t.Fatal(err)
	}
	if !(movedPos < firstPos) {
		t.Fatalf("top position collided at float boundary: moved=%g first=%g", movedPos, firstPos)
	}
}

func TestPostgresReorderNullPositionUndoAndDryRunValidation(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := exportQueueDB(t, ctx)
	svc := New(dbc.Pool, nil)
	actor := Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}
	ids := make([]pgtype.UUID, 5)
	for i := range ids {
		ids[i] = pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,render_kind,segments,global_filters,document_snapshot,created_at) VALUES($1,$2,$3,$4,'queued',100,'export','[]','[]','{}',$5)`, ids[i], owner, project, fmt.Sprintf("null-%d", i), time.Now().Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	before, err := svc.List(ctx, actor, ListOptions{PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	original := make([]string, len(before.Jobs))
	for i, j := range before.Jobs {
		original[i] = j.ID
	}
	if _, err = svc.Reorder(ctx, actor, ReorderRequest{ID: original[0], ToBottom: true, DryRun: true}); err != nil {
		t.Fatalf("valid dry run: %v", err)
	}
	if _, err = svc.Reorder(ctx, actor, ReorderRequest{ID: uuid.NewString(), ToBottom: true, DryRun: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid dry run err=%v", err)
	}
	moved, err := svc.Reorder(ctx, actor, ReorderRequest{ID: original[0], ToBottom: true})
	if err != nil {
		t.Fatal(err)
	}
	after, err := svc.List(ctx, actor, ListOptions{PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if after.Jobs[len(after.Jobs)-1].ID != original[0] {
		t.Fatalf("to-bottom order=%v", after.Jobs)
	}
	if _, err = svc.Undo(ctx, actor, moved.EventID); err != nil {
		t.Fatalf("undo first null-position reorder: %v", err)
	}
	restored, err := svc.List(ctx, actor, ListOptions{PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	for i, j := range restored.Jobs {
		if j.ID != original[i] {
			t.Fatalf("undo order[%d]=%s want %s", i, j.ID, original[i])
		}
	}
	// A one-item move between adjacent integer positions uses a fractional gap, never a collision.
	placed, err := svc.Reorder(ctx, actor, ReorderRequest{ID: original[0], BeforeID: original[3]})
	if err != nil {
		t.Fatal(err)
	}
	between, err := svc.List(ctx, actor, ListOptions{PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{original[1], original[2], original[0], original[3], original[4]}
	for i, j := range between.Jobs {
		if j.ID != want[i] {
			t.Fatalf("before-anchor order[%d]=%s want %s", i, j.ID, want[i])
		}
	}
	if _, err = svc.Undo(ctx, actor, placed.EventID); err != nil {
		t.Fatalf("undo before-anchor: %v", err)
	}
	// IDs-only uses the request's visible-run order, then undo reconstructs the original positions.
	run, err := svc.Reorder(ctx, actor, ReorderRequest{IDs: []string{original[3], original[1]}})
	if err != nil {
		t.Fatal(err)
	}
	runPage, err := svc.List(ctx, actor, ListOptions{PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	want = []string{original[0], original[3], original[1], original[2], original[4]}
	for i, j := range runPage.Jobs {
		if j.ID != want[i] {
			t.Fatalf("ids-only order[%d]=%s want %s", i, j.ID, want[i])
		}
	}
	if _, err = svc.Undo(ctx, actor, run.EventID); err != nil {
		t.Fatalf("undo ids-only move: %v", err)
	}
	last, err := svc.List(ctx, actor, ListOptions{PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	for i, j := range last.Jobs {
		if j.ID != original[i] {
			t.Fatalf("bulk undo order[%d]=%s want %s", i, j.ID, original[i])
		}
	}
}

func TestPostgresRetryAttemptsAndCancelAcknowledgement(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := exportQueueDB(t, ctx)
	svc := New(dbc.Pool, nil)
	actor := Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}
	retryID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot,attempts) VALUES($1,$2,$3,'retry','error','export','[]','[]','{}',0)`, retryID, owner, project); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Retry(ctx, actor, IDsRequest{IDs: []string{retryID.String(), retryID.String()}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate retry err=%v", err)
	}
	var initialAttempts int
	if err := dbc.QueryRow(ctx, "SELECT attempts FROM stitch_jobs WHERE id=$1", retryID).Scan(&initialAttempts); err != nil || initialAttempts != 0 {
		t.Fatalf("duplicate request changed attempts=%d err=%v", initialAttempts, err)
	}
	if _, err := svc.Retry(ctx, actor, IDsRequest{IDs: []string{retryID.String()}}); err != nil {
		t.Fatal(err)
	}
	var attempts int
	if err := dbc.QueryRow(ctx, "SELECT attempts FROM stitch_jobs WHERE id=$1", retryID).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("retry before claim attempts=%d err=%v", attempts, err)
	}
	lockedBy := "retry-attempt-test"
	claim, err := dbc.Queries(ctx).FindAndLockPendingStitchJob(ctx, &lockedBy)
	if err != nil {
		t.Fatal(err)
	}
	if claim.ID != retryID {
		t.Fatalf("claim id=%s want %s", claim.ID, retryID)
	}
	if err = dbc.QueryRow(ctx, "SELECT attempts FROM stitch_jobs WHERE id=$1", retryID).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("claim double-incremented attempts=%d err=%v", attempts, err)
	}
	cancelID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot,pid,locked_at,locked_by) VALUES($1,$2,$3,'cancel ack','processing','export','[]','[]','{}',4242,now(),'worker')`, cancelID, owner, project); err != nil {
		t.Fatal(err)
	}
	ackDone := make(chan error, 1)
	go func() {
		for i := 0; i < 100; i++ {
			var status string
			if e := dbc.QueryRow(ctx, "SELECT status::text FROM stitch_jobs WHERE id=$1", cancelID).Scan(&status); e != nil {
				ackDone <- e
				return
			}
			if status == "cancelled" {
				ackDone <- dbc.Queries(ctx).AckCancelledStitchJob(ctx, cancelID)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		ackDone <- fmt.Errorf("cancel status was not visible to worker")
	}()
	result, err := svc.Cancel(ctx, actor, IDsRequest{IDs: []string{cancelID.String()}})
	if err != nil {
		t.Fatal(err)
	}
	if e := <-ackDone; e != nil {
		t.Fatal(e)
	}
	if len(result.Killed) != 1 || result.Killed[0] != cancelID.String() {
		t.Fatalf("cancel result=%+v", result)
	}
	readyID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,'already ready','ready','export','[]','[]','{}')`, readyID, owner, project); err != nil {
		t.Fatal(err)
	}
	result, err = svc.Cancel(ctx, actor, IDsRequest{IDs: []string{readyID.String()}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Updated != 0 || len(result.Killed) != 0 {
		t.Fatalf("completed export was treated as cancelled: %+v", result)
	}
}

func TestPostgresConcurrentReorderAndClaimHaveNoDuplicateClaims(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := exportQueueDB(t, ctx)
	svc := New(dbc.Pool, nil)
	actor := Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}
	ids := make([]pgtype.UUID, 24)
	for i := range ids {
		ids[i] = pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,$4,'queued','export','[]','[]','{}')`, ids[i], owner, project, fmt.Sprintf("race-%02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 12; i++ {
			id := ids[i].String()
			_, e := svc.Reorder(ctx, actor, ReorderRequest{ID: id, ToBottom: true})
			if e != nil && !errors.Is(e, ErrInvalid) {
				errs <- e
				return
			}
		}
	}()
	claimed := make(chan string, 24)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			lockedBy := "parallel"
			for {
				job, e := dbc.Queries(ctx).FindAndLockPendingStitchJob(ctx, &lockedBy)
				if errors.Is(e, pgx.ErrNoRows) {
					return
				}
				if e != nil {
					errs <- e
					return
				}
				claimed <- job.ID.String()
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	close(claimed)
	seen := map[string]bool{}
	for id := range claimed {
		if seen[id] {
			t.Fatalf("duplicate claim %s", id)
		}
		seen[id] = true
	}
	if len(seen) != len(ids) {
		t.Fatalf("claimed %d unique jobs, want %d", len(seen), len(ids))
	}
}

func TestPostgresFilteredListKeepsGlobalQueuePositionAndEstimate(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := exportQueueDB(t, ctx)
	svc := New(dbc.Pool, nil)
	actor := Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}
	if _, err := dbc.Exec(ctx, `UPDATE export_queue_control SET concurrency=1 WHERE id=true`); err != nil {
		t.Fatal(err)
	}
	activeID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,queue_pos,render_kind,segments,global_filters,document_snapshot,duration_seconds,progress_speed,last_progress_at,started_at) VALUES($1,$2,$3,'active estimate','processing',100,0,'export','[]','[]','{}',10,0.5,now(),now())`, activeID, owner, project); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,queue_pos,render_kind,segments,global_filters,document_snapshot,duration_seconds) VALUES($1,$2,$3,$4,'queued',100,$5,'export','[]','[]','{}',10)`, id, owner, project, fmt.Sprintf("estimate-%d", i+1), i); err != nil {
			t.Fatal(err)
		}
	}
	page, err := svc.List(ctx, actor, ListOptions{Query: "estimate-3", PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Jobs) != 1 {
		t.Fatalf("filtered jobs=%d", len(page.Jobs))
	}
	job := page.Jobs[0]
	if job.Position != 3 {
		t.Fatalf("filtered position=%d want 3", job.Position)
	}
	if job.EstimatedStartAt == nil || job.EstimatedStartSeconds == nil || *job.EstimatedStartSeconds < 19.9 {
		t.Fatalf("filtered estimate=%+v seconds=%v", job.EstimatedStartAt, job.EstimatedStartSeconds)
	}
}

func TestPostgresWorkerRawConcurrencyZeroAndUISteps(t *testing.T) {
	ctx := context.Background()
	dbc, owner, _ := exportQueueDB(t, ctx)
	svc := New(dbc.Pool, nil)
	actor := Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}
	zero := 0
	if _, err := svc.SetWorker(ctx, actor, WorkerRequest{Concurrency: &zero}); err != nil {
		t.Fatalf("set uncapped concurrency: %v", err)
	}
	state, err := svc.Queue(ctx, actor)
	if err != nil || state.Concurrency != 0 {
		t.Fatalf("raw uncapped concurrency=%d err=%v", state.Concurrency, err)
	}
	minus := -1
	dry, err := svc.SetWorker(ctx, actor, WorkerRequest{Step: &minus, DryRun: true})
	if err != nil || dry.Concurrency == nil || *dry.Concurrency != 1 {
		t.Fatalf("step dry-run from zero=%+v err=%v", dry.Concurrency, err)
	}
	thirtyTwo := 32
	if _, err := svc.SetWorker(ctx, actor, WorkerRequest{Concurrency: &thirtyTwo}); err != nil {
		t.Fatalf("set raw concurrency 32: %v", err)
	}
	state, err = svc.Queue(ctx, actor)
	if err != nil || state.Concurrency != 32 {
		t.Fatalf("raw concurrency after update=%d err=%v", state.Concurrency, err)
	}
	if _, err := svc.SetWorker(ctx, actor, WorkerRequest{Step: &minus}); err != nil {
		t.Fatalf("step existing raw value: %v", err)
	}
	state, err = svc.Queue(ctx, actor)
	if err != nil || state.Concurrency != 8 {
		t.Fatalf("UI step should clamp to 8, got=%d err=%v", state.Concurrency, err)
	}
}
