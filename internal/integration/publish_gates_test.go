//go:build integration

package integration

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestApprovedBotLockAndUploadSpans(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,revision,upload_ready_revision,review_status) VALUES($1,$2,'Approved',3,3,'upload')`, project, user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET title='Person edit' WHERE id=$1`, project); err != nil {
		t.Fatalf("person edit: %v", err)
	}
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT set_config('rewind.actor','bot',true)`); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `UPDATE stitch_projects SET title='Bot edit' WHERE id=$1`, project)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "stitch_approved_locked" {
		t.Fatalf("bot edit err=%v", err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET youtube_video_id='abcdefghijk' WHERE id=$1`, project); err != nil {
		t.Fatalf("confirm id: %v", err)
	}
	var spans int
	if err = dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM youtube_upload_spans WHERE project_id=$1`, project).Scan(&spans); err != nil {
		t.Fatal(err)
	}
	if spans != 0 {
		t.Fatalf("empty project snapshot spans=%d", spans)
	}
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Pool.Exec(ctx, `INSERT INTO stitch_source_coverage(project_id,video_id,coverage) VALUES($1,$2,'{[0,5000000)}'::int8multirange)`, project, video); err != nil {
		t.Fatal(err)
	}
	blank := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title) VALUES($1,$2,'Snap')`, blank, user); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Pool.Exec(ctx, `INSERT INTO stitch_source_coverage(project_id,video_id,coverage) VALUES($1,$2,'{[0,5000000)}'::int8multirange)`, blank, video); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET youtube_video_id='snapvideoid1' WHERE id=$1`, blank); err != nil {
		t.Fatal(err)
	}
	if err = dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM youtube_upload_spans WHERE project_id=$1`, blank).Scan(&spans); err != nil {
		t.Fatal(err)
	}
	if spans != 1 {
		t.Fatalf("spans=%d", spans)
	}
	if _, err = dbc.Pool.Exec(ctx, `UPDATE stitch_source_coverage SET coverage='{[9,10)}'::int8multirange WHERE project_id=$1`, blank); err != nil {
		t.Fatal(err)
	}
	var coverage string
	if err = dbc.Pool.QueryRow(ctx, `SELECT coverage::text FROM youtube_upload_spans WHERE project_id=$1`, blank).Scan(&coverage); err != nil {
		t.Fatal(err)
	}
	if coverage != "{[0,5000000)}" {
		t.Fatalf("snapshot changed to %s", coverage)
	}
}

func TestSameWorkAllowsAShortInsideALong(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	long := insertCoverageProject(t, dbc, user, video, "{[0,20000000)}")
	same := insertCoverageProject(t, dbc, user, video, "{[0,20000000)}")
	var state string
	var other pgtype.UUID
	err := dbc.Pool.QueryRow(ctx, `SELECT state, project_id FROM stitch_same_work($1)`, same).Scan(&state, &other)
	if err != nil {
		t.Fatal(err)
	}
	if state != "existing_work" || other != long {
		t.Fatalf("state=%s other=%v long=%v", state, other, long)
	}
	short := insertCoverageProject(t, dbc, user, video, "{[1000000,3000000)}")
	err = dbc.Pool.QueryRow(ctx, `SELECT state FROM stitch_same_work($1)`, short).Scan(&state)
	if err == nil {
		t.Fatalf("short inside a long returned %s", state)
	}
}

func TestExportAttemptBudgetStops(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	job := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,revision) VALUES($1,$2,'Export',4)`, project, user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,title,project_id,render_kind,project_revision,status) VALUES($1,$2,'Export',$3,'export',4,'error')`, job, user, project); err != nil {
		t.Fatal(err)
	}
	q := dbc.Queries(ctx)
	note := func(msg, class string, cap int32) *db.NoteStitchExportAttemptRow {
		t.Helper()
		row, err := q.NoteStitchExportAttempt(ctx, &db.NoteStitchExportAttemptParams{JobID: job, FailureClass: class, ErrorText: msg, Cap: cap})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	first := note("ffmpeg I/O error", "transient", 3)
	if first.Status != "open" || first.Attempts != 1 || first.OldStatus != "" {
		t.Fatalf("first %+v", first)
	}
	second := note("ffmpeg I/O error", "transient", 3)
	if second.Attempts != 2 || second.Status != "open" {
		t.Fatalf("second %+v", second)
	}
	third := note("ffmpeg I/O error", "transient", 3)
	if third.Status != "needs_attention" || third.Attempts != 3 {
		t.Fatalf("third %+v", third)
	}
	again := note("ffmpeg I/O error", "transient", 3)
	if again.OldStatus != "needs_attention" || again.Attempts != 3 {
		t.Fatalf("again %+v", again)
	}
	other := note("a different ffmpeg string", "transient", 3)
	if other.OldStatus != "needs_attention" {
		t.Fatalf("new string reset the budget %+v", other)
	}
	var blocked int
	if err := dbc.Pool.QueryRow(ctx, `
		SELECT count(*) FROM stitch_jobs j
		WHERE j.id=$1 AND NOT EXISTS (
			SELECT 1 FROM stitch_export_attempts budget
			WHERE budget.project_id = j.project_id
			  AND budget.project_revision = COALESCE(j.project_revision, 0)
			  AND budget.status = 'needs_attention'
		)`, job).Scan(&blocked); err != nil {
		t.Fatal(err)
	}
	if blocked != 0 {
		t.Fatal("needs_attention job is still claimable")
	}
	fresh := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,title,project_id,render_kind,project_revision,status,attempts) VALUES($1,$2,'Fresh',$3,'export',4,'queued',0)`, fresh, user, project); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `
		SELECT count(*) FROM stitch_jobs j
		WHERE j.id=$1 AND NOT EXISTS (
			SELECT 1 FROM stitch_export_attempts budget
			WHERE budget.project_id = j.project_id
			  AND budget.project_revision = COALESCE(j.project_revision, 0)
			  AND budget.status = 'needs_attention'
		)`, fresh).Scan(&blocked); err != nil {
		t.Fatal(err)
	}
	if blocked != 0 {
		t.Fatal("a new job restarted the budget")
	}
}

func insertCoverageProject(t *testing.T, dbc *db.DatabaseConnection, user, video pgtype.UUID, coverage string) pgtype.UUID {
	t.Helper()
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	ctx := t.Context()
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,document) VALUES($1,$2,'Cut','{"width":1920,"height":1080}')`, id, user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_source_coverage(project_id,video_id,coverage) VALUES($1,$2,$3::int8multirange)`, id, video, coverage); err != nil {
		t.Fatal(err)
	}
	return id
}
