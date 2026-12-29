//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestUnlockUploadedKeepsYouTubeAndSlot(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	owner := insertCreatorTestUser(t, dbc)
	other := insertCreatorTestUser(t, dbc)

	project := insertApprovedProject(t, dbc, owner, "Fix and reupload")
	if _, err := dbc.Pool.Exec(ctx, `
		UPDATE stitch_projects
		SET youtube_video_id='abcdefghijk', review_note='keep this', upload_ready_at=now(), upload_ready_by=$2
		WHERE id=$1`, project, owner); err != nil {
		t.Fatal(err)
	}
	item, _ := insertCalendarHold(t, dbc, project, "published", false)
	assertBotTitle(t, ctx, dbc, project, "Bot before unlock", true)

	if _, err := stitch.NewStore(dbc).UnlockUploaded(ctx, other, project); !errors.Is(err, stitch.ErrNotFound) {
		t.Fatalf("stranger err=%v", err)
	}
	assertStillApproved(t, dbc, project)

	result, err := stitch.NewStore(dbc).UnlockUploaded(ctx, owner, project)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != stitch.ReviewWorking || !result.Changed {
		t.Fatalf("result=%+v", result)
	}
	assertUnlocked(t, ctx, dbc, project, "abcdefghijk", "keep this")
	assertHoldKept(t, dbc, item, "published")
	assertBotTitle(t, ctx, dbc, project, "Bot after unlock", false)

	again, err := stitch.NewStore(dbc).UnlockUploaded(ctx, owner, project)
	if err != nil || again.Changed || again.Status != stitch.ReviewWorking {
		t.Fatalf("again=%+v err=%v", again, err)
	}
	if _, err = stitch.SendBackFromApproved(ctx, dbc, project, owner, "bad cover"); !errors.Is(err, stitch.ErrReviewScheduled) {
		t.Fatalf("send-back err=%v", err)
	}
	if _, err = stitch.ApplyReview(ctx, dbc.Queries(ctx), project, owner, stitch.ActionMarkUpload); !errors.Is(err, stitch.ErrReviewUploaded) {
		t.Fatalf("mark upload err=%v", err)
	}

	plain := insertApprovedProject(t, dbc, owner, "Not uploaded")
	if _, err = stitch.NewStore(dbc).UnlockUploaded(ctx, owner, plain); !errors.Is(err, stitch.ErrReviewNotUploaded) {
		t.Fatalf("plain err=%v", err)
	}
	assertStillApproved(t, dbc, plain)

	rowOnly := insertApprovedProject(t, dbc, owner, "Upload row only")
	exportID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Pool.Exec(ctx, `
		INSERT INTO youtube_uploads(
			export_kind, export_id, project_id, status, youtube_video_id, privacy,
			uploaded_at, processing_status, file_size_bytes, file_modified_at_ns)
		VALUES('stitch',$1,$2,'uploaded','rowvideoid1','public',now(),'succeeded',10,1)`, exportID, rowOnly); err != nil {
		t.Fatal(err)
	}
	if _, err = stitch.SendBackFromApproved(ctx, dbc, rowOnly, owner, "bad cover"); !errors.Is(err, stitch.ErrReviewUploaded) {
		t.Fatalf("upload-row send-back err=%v", err)
	}
	opened, err := stitch.NewStore(dbc).UnlockUploaded(ctx, owner, rowOnly)
	if err != nil || !opened.Changed {
		t.Fatalf("row unlock=%+v err=%v", opened, err)
	}
	var video string
	if err = dbc.Pool.QueryRow(ctx, `SELECT COALESCE(youtube_video_id,'') FROM stitch_projects WHERE id=$1`, rowOnly).Scan(&video); err != nil {
		t.Fatal(err)
	}
	if video != "" {
		t.Fatalf("project youtube id changed to %q", video)
	}
	var uploads int
	if err = dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM youtube_uploads WHERE project_id=$1 AND status='uploaded'`, rowOnly).Scan(&uploads); err != nil {
		t.Fatal(err)
	}
	if uploads != 1 {
		t.Fatalf("uploads=%d", uploads)
	}
}

func assertUnlocked(t *testing.T, ctx context.Context, dbc *db.DatabaseConnection, project pgtype.UUID, youtubeID, note string) {
	t.Helper()
	var status, stored, video string
	var ready *int64
	var marked pgtype.Timestamptz
	err := dbc.Pool.QueryRow(ctx, `
		SELECT review_status, review_note, COALESCE(youtube_video_id,''), upload_ready_revision, upload_ready_at
		FROM stitch_projects WHERE id=$1`, project).Scan(&status, &stored, &video, &ready, &marked)
	if err != nil {
		t.Fatal(err)
	}
	if status != "" || stored != note || video != youtubeID || ready != nil || marked.Valid {
		t.Fatalf("status=%q note=%q video=%q ready=%v marked=%v", status, stored, video, ready, marked.Valid)
	}
}

func assertBotTitle(t *testing.T, ctx context.Context, dbc *db.DatabaseConnection, project pgtype.UUID, title string, locked bool) {
	t.Helper()
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT set_config('rewind.actor','bot',true)`); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `UPDATE stitch_projects SET title=$2 WHERE id=$1`, project, title)
	var pgErr *pgconn.PgError
	if locked {
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != "stitch_approved_locked" {
			t.Fatalf("bot edit err=%v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}
