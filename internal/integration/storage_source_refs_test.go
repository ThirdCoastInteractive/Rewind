//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/storage"
)

func TestStorageSourceReferencesFollowNestedExports(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	_, channels := creatorFixture(t, dbc, "source-refs-"+uuid.NewString(), 1)
	video := insertCreatorTestVideo(t, dbc, user, channels[0], "source", 90, 20)
	clip, nested, outer, project := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,0,5,5,$3,'source')`, clip, video, user); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,segments) VALUES($1,$2,$3::jsonb),($4,$2,$5::jsonb)`, nested, user, fmt.Sprintf(`[{"clip_id":%q}]`, clip), outer, fmt.Sprintf(`[{"export_job_id":%q}]`, nested)); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,document) VALUES($1,$2,$3::jsonb)`, project, user, fmt.Sprintf(`{"segments":[{"export_job_id":%q}]}`, outer)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM storage_project_video_refs WHERE project_id=$1 AND video_id=$2`, project, video).Scan(&n); err != nil || n != 1 {
		t.Fatalf("nested source references=%d err=%v", n, err)
	}
	plan, err := storage.PlanDelete(ctx, dbc, storage.Video, uuid.UUID(video.Bytes), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !hasStorageBlocker(plan.Blockers, "stitch_project", project.String()) {
		t.Fatalf("nested project did not block deletion: %+v", plan.Blockers)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET video_path='fixture.mp4' WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET video_path=NULL WHERE id=$1`, video); err == nil {
		t.Fatal("cold release removed a referenced source")
	}
	second := insertCreatorTestVideo(t, dbc, user, channels[0], "other source", 90, 20)
	if _, err := dbc.Pool.Exec(ctx, `UPDATE clips SET video_id=$2 WHERE id=$1`, clip, second); err == nil {
		t.Fatal("clip source changed behind the reference index")
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_jobs SET segments='[]' WHERE id=$1`, nested); err == nil {
		t.Fatal("nested export source changed behind the reference index")
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET archived_at=now() WHERE id=$1`, project); err != nil {
		t.Fatal(err)
	}
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM storage_project_video_refs WHERE project_id=$1`, project).Scan(&n); err != nil || n != 0 {
		t.Fatalf("archived references=%d err=%v", n, err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET storage_purge_claimed_at=now() WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,0,5,5,$3,'late')`, uuid.New(), video, user); err == nil {
		t.Fatal("new clip referenced a video after cleanup was claimed")
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO clip_exports(clip_id,created_by,file_path) VALUES($1,$2,'fixture')`, clip, user); err == nil {
		t.Fatal("new clip export referenced a video after cleanup was claimed")
	}
	if err := storage.SetProtected(ctx, dbc, storage.Video, uuid.UUID(video.Bytes), true); err == nil {
		t.Fatal("changed protection after cleanup was claimed")
	}
	if err := storage.SetProtected(ctx, dbc, storage.Channel, uuid.UUID(channels[0].Bytes), true); err == nil {
		t.Fatal("changed channel protection after child cleanup was claimed")
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET archived_at=NULL WHERE id=$1`, project); err == nil {
		t.Fatal("claimed video was referenced by an unarchived project")
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,document) VALUES($1,$2,$3::jsonb)`, pgtype.UUID{Bytes: uuid.New(), Valid: true}, user, fmt.Sprintf(`{"segments":[{"video_id":%q}]}`, uuid.UUID(video.Bytes))); err == nil {
		t.Fatal("claimed video was referenced by a new project")
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,document) VALUES($1,$2,$3::jsonb)`, uuid.New(), user, fmt.Sprintf(`{"segments":[{"video_id":%q}]}`, uuid.New())); err == nil {
		t.Fatal("missing video was silently omitted from project references")
	}
}

func TestStorageClaimSerializesProjectReferences(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	_, channels := creatorFixture(t, dbc, "source-claim-"+uuid.NewString(), 1)
	video := insertCreatorTestVideo(t, dbc, user, channels[0], "source", 90, 20)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT id FROM videos WHERE id=$1 FOR UPDATE`, video); err != nil {
		t.Fatal(err)
	}
	project := uuid.New()
	completed := make(chan error, 1)
	go func() {
		_, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,document) VALUES($1,$2,$3::jsonb)`, project, user, fmt.Sprintf(`{"segments":[{"video_id":%q}]}`, uuid.UUID(video.Bytes)))
		completed <- err
	}()
	select {
	case err := <-completed:
		t.Fatalf("project reference did not wait for claim: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := tx.Exec(ctx, `UPDATE videos SET storage_purge_claimed_at=now() WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-completed:
		if err == nil {
			t.Fatal("project referenced a video after its purge claim")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("source reference did not resolve after claim")
	case <-ctx.Done():
		t.Fatal(context.Cause(ctx))
	}
}

func TestStorageCleanupClaimPersistsAndBlocksNewSources(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	_, channels := creatorFixture(t, dbc, "cleanup-claim-"+uuid.NewString(), 1)
	video := insertCreatorTestVideo(t, dbc, user, channels[0], "source", 90, 20)
	deletion, item := uuid.New(), uuid.New()
	job := uuid.New()
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO editorial_jobs(id,owner_id,title,formats,profile) VALUES($1,$2,'Preserve this assignment','{shortform}','{}')`, job, user); err != nil {
		t.Fatal(err)
	}
	const link = `INSERT INTO editorial_sources(job_id,video_id,ordinal) VALUES ($1,$2,0)`
	if _, err := dbc.Pool.Exec(ctx, link, job, video); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	plan, err := storage.PlanDelete(ctx, dbc, storage.Video, uuid.UUID(video.Bytes), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Blockers) != 1 || plan.Blockers[0].Kind != "clipping_job" || plan.Blockers[0].ID != job.String() {
		t.Fatalf("missing clipping assignment blocker: %+v", plan.Blockers)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET deleted_at=now(),purge_after=now()-interval '1 hour' WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO storage_deletions(id,target_kind,target_id,actor,dry_run,force,status) VALUES($1,'video',$2,'test',false,false,'pending')`, deletion, video); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO storage_cleanup_items(id,deletion_id,video_id,media_root,snapshot_ready) VALUES($1,$2,$3,$4,true)`, item, deletion, video, root); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); !errors.Is(err, storage.ErrCleanupBlocked) {
		t.Fatalf("expected deletion block for assignment, got %v", err)
	}
	if _, err := dbc.Pool.Exec(ctx, `DELETE FROM editorial_sources WHERE job_id=$1`, job); err != nil {
		t.Fatal(err)
	}
	claim, err := storage.ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if claim.ItemID != item || claim.VideoID != uuid.UUID(video.Bytes) || claim.MediaRoot != root {
		t.Fatalf("claim=%+v", claim)
	}
	var state, parentState string
	if err := dbc.Pool.QueryRow(ctx, `SELECT i.state,d.status FROM storage_cleanup_items i JOIN storage_deletions d ON d.id=i.deletion_id WHERE i.id=$1`, item).Scan(&state, &parentState); err != nil {
		t.Fatal(err)
	}
	if state != "claimed" || parentState != "purging" {
		t.Fatalf("claim states=%q %q", state, parentState)
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,0,5,5,$3,'late')`, uuid.New(), video, user); err == nil {
		t.Fatal("claimed source accepted new clip")
	}
	if _, err := dbc.Pool.Exec(ctx, link, job, video); err == nil {
		t.Fatal("claimed source accepted a new clipping assignment")
	}
	if _, err := storage.ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err == nil {
		t.Fatal("duplicate claim accepted")
	}
}

func TestStorageCleanupQueuesChannelPerVideo(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	_, channels := creatorFixture(t, dbc, "cleanup-channel-"+uuid.NewString(), 1)
	first := insertCreatorTestVideo(t, dbc, user, channels[0], "first", 90, 20)
	second := insertCreatorTestVideo(t, dbc, user, channels[0], "second", 90, 20)
	if _, err := dbc.Pool.Exec(ctx, `UPDATE channels SET deleted_at=now(),purge_after=now()-interval '1 hour' WHERE id=$1`, channels[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET deleted_at=now(),purge_after=now()-interval '1 hour' WHERE id=ANY($1::uuid[])`, []pgtype.UUID{first, second}); err != nil {
		t.Fatal(err)
	}
	deletion := uuid.New()
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO storage_deletions(id,target_kind,target_id,actor,dry_run,force,status) VALUES($1,'channel',$2,'test',false,false,'pending')`, deletion, channels[0]); err != nil {
		t.Fatal(err)
	}
	if err := storage.QueueDueCleanup(ctx, dbc, time.Now().Add(time.Second), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE storage_cleanup_items SET snapshot_ready=true WHERE deletion_id=$1`, deletion); err != nil {
		t.Fatal(err)
	}
	var count int
	var item uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*),min(id::text)::uuid FROM storage_cleanup_items WHERE deletion_id=$1`, deletion).Scan(&count, &item); err != nil || count != 2 {
		t.Fatalf("queued=%d err=%v", count, err)
	}
	if _, err := storage.ClaimCleanupItem(ctx, dbc, item, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE channels SET protected=true WHERE id=$1`, channels[0]); err == nil {
		t.Fatal("claimed channel accepted protection change")
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET channel_row_id=$1 WHERE id=$2`, channels[0], first); err == nil {
		t.Fatal("claimed channel accepted video reassignment")
	}
}
