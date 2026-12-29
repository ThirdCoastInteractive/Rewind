//go:build integration

package integration

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestStitchReviewLocksContentButAllowsReviewAndReturn(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	thumbnail := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title) VALUES($1,$2,'Before')`, project, user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_thumbnails(id,project_id,size_preset,spec,author_kind,author_id,last_editor_kind) VALUES($1,$2,'yt','{}','human',$3,'human')`, thumbnail, project, user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET review_status='review' WHERE id=$1`, project); err != nil {
		t.Fatal(err)
	}
	assertLocked := func(err error) {
		t.Helper()
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != "stitch_review_locked" {
			t.Fatalf("expected review lock error, got %v", err)
		}
	}
	for _, query := range []string{
		`UPDATE stitch_projects SET title='After' WHERE id=$1`,
		`UPDATE stitch_projects SET document='{"segments":[]}' WHERE id=$1`,
		`UPDATE stitch_projects SET description='changed' WHERE id=$1`,
	} {
		_, err := dbc.Pool.Exec(ctx, query, project)
		assertLocked(err)
	}
	_, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET thumbnail_id=$2 WHERE id=$1`, project, thumbnail)
	assertLocked(err)
	_, err = dbc.Pool.Exec(ctx, `UPDATE stitch_thumbnails SET spec='{"changed":true}' WHERE id=$1`, thumbnail)
	assertLocked(err)
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET review_marks='[]', review_note='Please change this' WHERE id=$1`, project); err != nil {
		t.Fatalf("review actions blocked: %v", err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET review_status='' WHERE id=$1`, project); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET title='After' WHERE id=$1`, project); err != nil {
		t.Fatalf("returned project remains locked: %v", err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_thumbnails SET spec='{"changed":true}' WHERE id=$1`, thumbnail); err != nil {
		t.Fatalf("returned thumbnail remains locked: %v", err)
	}
	// A thumbnail edit that races with submission must observe the committed
	// review state, even if the request started while submission held the row.
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE stitch_projects SET review_status='review' WHERE id=$1`, project); err != nil {
		t.Fatal(err)
	}
	editDone := make(chan error, 1)
	go func() {
		_, err := dbc.Pool.Exec(ctx, `UPDATE stitch_thumbnails SET name='late edit' WHERE id=$1`, thumbnail)
		editDone <- err
	}()
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	assertLocked(<-editDone)
}

func TestStitchReviewDropArchivesFromReview(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	project := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title) VALUES($1,$2,'Drop me')`, project, user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET review_status='review' WHERE id=$1`, project); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET archived_at=now() WHERE id=$1`, project); err == nil {
		t.Fatal("archiving a review project without dropping it")
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET archived_at=now(), review_status='dropped' WHERE id=$1`, project); err != nil {
		t.Fatalf("drop archive: %v", err)
	}
}
