//go:build integration

package integration

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/archival"
	"thirdcoast.systems/rewind/internal/db"
)

func TestUserLibraryRequests(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	first, second := insertCreatorTestUser(t, dbc), insertCreatorTestUser(t, dbc)
	url := "https://fixture.invalid/" + uuid.NewString()
	results := make([]*archival.EnqueueResult, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, user := range []pgtype.UUID{first, second} {
		wg.Add(1)
		go func(i int, user pgtype.UUID) {
			defer wg.Done()
			results[i], errs[i] = archival.EnqueueURL(ctx, q, url, user)
		}(i, user)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if results[0].Job.ID != results[1].Job.ID {
		t.Fatal("concurrent submitters created duplicate jobs")
	}
	video := insertCreatorTestVideo(t, dbc, first, pgtype.UUID{}, "", 1, 1)
	if _, err := dbc.Pool.Exec(ctx, "UPDATE download_jobs SET video_id=$1 WHERE id=$2", video, results[0].Job.ID); err != nil {
		t.Fatal(err)
	}
	assertSaved := func(user pgtype.UUID, want bool) {
		t.Helper()
		got, err := q.IsUserVideoSaved(ctx, &db.IsUserVideoSavedParams{UserID: user, VideoID: video})
		if err != nil || got != want {
			t.Fatalf("saved=%v want %v: %v", got, want, err)
		}
	}
	assertSaved(first, true)
	assertSaved(second, true)
	if err := q.RemoveUserVideo(ctx, &db.RemoveUserVideoParams{UserID: second, VideoID: video}); err != nil {
		t.Fatal(err)
	}
	// A retry/repair touching the same link must not resurrect a removal.
	if _, err := dbc.Pool.Exec(ctx, "UPDATE download_jobs SET video_id=video_id WHERE id=$1", results[0].Job.ID); err != nil {
		t.Fatal(err)
	}
	assertSaved(second, false)
	if err := q.RecordUserDownloadRequest(ctx, &db.RecordUserDownloadRequestParams{UserID: second, DownloadJobID: results[0].Job.ID, TenantID: db.OSSTenant()}); err != nil {
		t.Fatal(err)
	}
	assertSaved(second, true)
	// Cross-tenant requests do not attach, even when presented with a known job.
	foreign := insertCreatorTestUser(t, dbc)
	tenant := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if err := q.RecordUserDownloadRequest(ctx, &db.RecordUserDownloadRequestParams{UserID: foreign, DownloadJobID: results[0].Job.ID, TenantID: tenant}); err != nil {
		t.Fatal(err)
	}
	assertSaved(foreign, false)
}

func TestUserLibraryRequestRacesAttachment(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	owner, requester := insertCreatorTestUser(t, dbc), insertCreatorTestUser(t, dbc)
	job, err := q.EnqueueDownloadJob(ctx, &db.EnqueueDownloadJobParams{URL: "https://fixture.invalid/" + uuid.NewString(), ArchivedBy: owner, ExtraArgs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	video := insertCreatorTestVideo(t, dbc, owner, pgtype.UUID{}, "", 1, 1)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "UPDATE download_jobs SET video_id=$1 WHERE id=$2", video, job.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- q.RecordUserDownloadRequest(ctx, &db.RecordUserDownloadRequestParams{UserID: requester, DownloadJobID: job.ID, TenantID: db.OSSTenant()})
	}()
	// Prove the request actually waits on the attachment transaction before
	// releasing it; this exercises the stale outer snapshot, not just ordering.
	deadline := time.Now().Add(3 * time.Second)
	for {
		var waiting bool
		err := dbc.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE '%INSERT INTO user_download_requests%' AND pid<>pg_backend_pid())`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("request did not block on attachment lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	saved, err := q.IsUserVideoSaved(ctx, &db.IsUserVideoSavedParams{UserID: requester, VideoID: video})
	if err != nil || !saved {
		t.Fatalf("racing requester was lost: %v", err)
	}
}

func TestUserLibraryIntentRacesPlaylistChild(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	owner, requester := insertCreatorTestUser(t, dbc), insertCreatorTestUser(t, dbc)
	parent, err := q.EnqueuePlaylistJob(ctx, &db.EnqueuePlaylistJobParams{URL: "https://fixture.invalid/playlist", ArchivedBy: owner})
	if err != nil {
		t.Fatal(err)
	}
	video := insertCreatorTestVideo(t, dbc, owner, pgtype.UUID{}, "", 1, 1)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := q.WithTx(tx).RecordUserDownloadRequest(ctx, &db.RecordUserDownloadRequestParams{UserID: requester, DownloadJobID: parent.ID, TenantID: db.OSSTenant()}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := dbc.Pool.Exec(ctx, `INSERT INTO download_jobs(url,archived_by,parent_job_id,video_id) VALUES($1,$2,$3,$4)`, "https://fixture.invalid/"+uuid.NewString(), owner, parent.ID, video)
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var waiting bool
		if err := dbc.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE '%INSERT INTO download_jobs%' AND pid<>pg_backend_pid())`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child insertion did not wait for parent intent")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	saved, err := q.IsUserVideoSaved(ctx, &db.IsUserVideoSavedParams{UserID: requester, VideoID: video})
	if err != nil || !saved {
		t.Fatalf("racing playlist intent lost: %v", err)
	}
}

func TestUserLibraryPlaylistLateRequest(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	owner, late := insertCreatorTestUser(t, dbc), insertCreatorTestUser(t, dbc)
	parent, err := q.EnqueuePlaylistJob(ctx, &db.EnqueuePlaylistJobParams{URL: "https://fixture.invalid/playlist", ArchivedBy: owner})
	if err != nil {
		t.Fatal(err)
	}
	child := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	video := insertCreatorTestVideo(t, dbc, owner, pgtype.UUID{}, "", 1, 1)
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO download_jobs(id,url,archived_by,parent_job_id,video_id) VALUES($1,$2,$3,$4,$5)`, child, fmt.Sprint("https://fixture.invalid/", child), owner, parent.ID, video); err != nil {
		t.Fatal(err)
	}
	// Joining after child completion propagates to already materialized children.
	if err := q.RecordUserDownloadRequest(ctx, &db.RecordUserDownloadRequestParams{UserID: late, DownloadJobID: parent.ID, TenantID: db.OSSTenant()}); err != nil {
		t.Fatal(err)
	}
	saved, err := q.IsUserVideoSaved(ctx, &db.IsUserVideoSavedParams{UserID: late, VideoID: video})
	if err != nil || !saved {
		t.Fatalf("late playlist requester missing: %v", err)
	}
	if err := q.RemoveUserVideo(ctx, &db.RemoveUserVideoParams{UserID: late, VideoID: video}); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, "UPDATE download_jobs SET video_id=video_id WHERE id=$1", child); err != nil {
		t.Fatal(err)
	}
	saved, err = q.IsUserVideoSaved(ctx, &db.IsUserVideoSavedParams{UserID: late, VideoID: video})
	if err != nil || saved {
		t.Fatalf("repair resurrected removed membership: %v", err)
	}
	// Children created after intent inherit it, including a removal that
	// predates completion; old intent cannot undo that explicit removal.
	nextVideo := insertCreatorTestVideo(t, dbc, owner, pgtype.UUID{}, "", 1, 1)
	if err := q.RemoveUserVideo(ctx, &db.RemoveUserVideoParams{UserID: late, VideoID: nextVideo}); err != nil {
		t.Fatal(err)
	}
	nextChild := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO download_jobs(id,url,archived_by,parent_job_id) VALUES($1,$2,$3,$4)`, nextChild, "https://fixture.invalid/"+uuid.NewString(), owner, parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, "UPDATE download_jobs SET video_id=$1 WHERE id=$2", nextVideo, nextChild); err != nil {
		t.Fatal(err)
	}
	saved, err = q.IsUserVideoSaved(ctx, &db.IsUserVideoSavedParams{UserID: late, VideoID: nextVideo})
	if err != nil || saved {
		t.Fatalf("late completion resurrected removal: %v", err)
	}
	if err := q.RecordUserDownloadRequest(ctx, &db.RecordUserDownloadRequestParams{UserID: late, DownloadJobID: parent.ID, TenantID: db.OSSTenant()}); err != nil {
		t.Fatal(err)
	}
	saved, err = q.IsUserVideoSaved(ctx, &db.IsUserVideoSavedParams{UserID: late, VideoID: nextVideo})
	if err != nil || !saved {
		t.Fatalf("explicit rearchive failed to restore membership: %v", err)
	}
}
