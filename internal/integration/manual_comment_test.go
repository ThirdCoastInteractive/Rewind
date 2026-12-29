//go:build integration

package integration

import (
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"testing"
	"thirdcoast.systems/rewind/internal/db"
	"time"
)

// This query-only test rolls back every fixture and never starts a fetch worker.
func TestManualCommentEnqueueDedupe(t *testing.T) {
	dbc, baseCtx := creatorTestDB(t)
	ctx, cancel := context.WithTimeout(baseCtx, 20*time.Second)
	defer cancel()
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	q := db.New(tx)
	newID := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	actor, video, otherVideo := newID(), newID(), newID()
	if _, err := tx.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", actor, actor.String()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []pgtype.UUID{video, otherVideo} {
		if _, err := tx.Exec(ctx, "INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'manual query fixture')", id, "https://www.youtube.com/watch?v="+id.String(), actor); err != nil {
			t.Fatal(err)
		}
	}
	enqueue := func(id pgtype.UUID, kind string) *db.DownloadJob {
		t.Helper()
		job, err := q.EnqueueManualCommentFetch(ctx, &db.EnqueueManualCommentFetchParams{VideoID: id, ArchivedBy: actor, Kind: kind})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	comments := enqueue(video, "comments")
	if comments.VideoID != video || comments.ArchivedBy != actor || comments.Kind != "comments" || comments.Status != "queued" || comments.Attempts != 0 {
		t.Fatalf("wrong selected request: %+v", comments)
	}
	if enqueue(video, "comments").ID != comments.ID {
		t.Fatal("queued duplicate created another job")
	}
	if _, err := tx.Exec(ctx, "UPDATE download_jobs SET status='processing',attempts=1 WHERE id=$1", comments.ID); err != nil {
		t.Fatal(err)
	}
	if got := enqueue(video, "comments"); got.ID != comments.ID || got.Status != "processing" || got.Attempts != 1 {
		t.Fatal("processing duplicate changed the active claim")
	}
	chat := enqueue(video, "live-chat")
	if chat.ID == comments.ID || chat.Kind != "live-chat" || enqueue(video, "live-chat").ID != chat.ID {
		t.Fatal("comments/chat requests do not dedupe independently")
	}
	if enqueue(otherVideo, "comments").ID == comments.ID {
		t.Fatal("different videos collided")
	}
	message := "fixture fetch failed"
	changed, err := q.MarkDownloadJobFailed(ctx, &db.MarkDownloadJobFailedParams{ID: comments.ID, LastError: &message})
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("failure finalizer changed %d rows, want 1", changed)
	}
	failed, err := q.GetDownloadJobByID(ctx, comments.ID)
	if err != nil {
		t.Fatal(err)
	}
	if failed.Status != "failed" || failed.LastError == nil || *failed.LastError != message || !failed.FinishedAt.Valid || failed.Attempts != 1 {
		t.Fatalf("failure not terminal: %+v", failed)
	}
	if err := q.RetryDownloadJob(ctx, comments.ID); err != nil {
		t.Fatal(err)
	}
	retried, err := q.GetDownloadJobByID(ctx, comments.ID)
	if err != nil {
		t.Fatal(err)
	}
	if retried.Status != "queued" || retried.LastError != nil || retried.FinishedAt.Valid || retried.Attempts != 0 {
		t.Fatalf("explicit retry damaged state: %+v", retried)
	}
	t.Log("PASS: queued/processing dedupe, independent kind/video, terminal failure, explicit retry; all fixtures rolled back, no fetch")
}
