//go:build integration

package integration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/storage"
)

func TestStorageChannelSafetyLifecycle(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	user := insertCreatorTestUser(t, dbc)
	_, channels := creatorFixture(t, dbc, "storage-safety-"+uuid.NewString(), 1)
	channelID := uuid.UUID(channels[0].Bytes)
	root := t.TempDir()
	videoIDs := make([]pgtype.UUID, 2)
	paths := make([]string, 2)
	var expectedBytes int64
	for i := range videoIDs {
		videoIDs[i] = insertCreatorTestVideo(t, dbc, user, channels[0], "safety fixture", 90, 20)
		videoDir := filepath.Join(root, uuid.UUID(videoIDs[i].Bytes).String())
		if err := os.MkdirAll(videoDir, 0700); err != nil {
			t.Fatal(err)
		}
		paths[i] = filepath.Join(videoDir, "source.mp4")
		content := []byte(fmt.Sprintf("fixture media %d", i))
		if err := os.WriteFile(paths[i], content, 0600); err != nil {
			t.Fatal(err)
		}
		expectedBytes += int64(len(content))
		if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET video_path=$2,thumbnail_path=NULL WHERE id=$1`, videoIDs[i], paths[i]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','vtt','fixture transcript','','[]')`, videoIDs[0]); err != nil {
		t.Fatal(err)
	}
	clipID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO clips(id,video_id,start_ts,end_ts,duration,created_by,title) VALUES($1,$2,0,5,5,$3,'safety clip')`, clipID, videoIDs[0], user); err != nil {
		t.Fatal(err)
	}

	plan, err := storage.PlanDelete(ctx, dbc, storage.Channel, channelID, root)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Bytes != expectedBytes || plan.FileCount != 2 || plan.Rows["videos"] != 2 || plan.Rows["channels"] != 1 || plan.Rows["video_transcripts"] != 1 {
		t.Fatalf("channel dry run = bytes %d files %d rows %#v, want %d bytes, 2 files, 2 videos, transcript", plan.Bytes, plan.FileCount, plan.Rows, expectedBytes)
	}
	if !hasStorageBlocker(plan.Blockers, "clip", uuid.UUID(clipID.Bytes).String()) {
		t.Fatalf("dry-run blockers=%+v, missing clip", plan.Blockers)
	}
	assertStorageUnchanged(t, ctx, dbc, channels[0], videoIDs, clipID, paths)
	if err := storage.Execute(ctx, dbc, plan, "safety-test", false, time.Hour, false); err == nil {
		t.Fatal("non-force delete passed an active clip blocker")
	}
	assertStorageUnchanged(t, ctx, dbc, channels[0], videoIDs, clipID, paths)

	projectID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	document := fmt.Sprintf(`{"segments":[{"id":"safety-segment","video_id":%q}]}`, uuid.UUID(videoIDs[1].Bytes).String())
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO stitch_projects(id,created_by,title,document,segments,global_filters) VALUES($1,$2,'safety project',$3::jsonb,'[]','[]')`, projectID, user, document); err != nil {
		t.Fatal(err)
	}
	if err := storage.Execute(ctx, dbc, plan, "safety-test", true, time.Hour, false); err == nil || !strings.Contains(err.Error(), "stitch_project") {
		t.Fatalf("force delete with active Stitch project error=%v", err)
	}
	var archivedAt *time.Time
	if err := dbc.Pool.QueryRow(ctx, `SELECT archived_at FROM clips WHERE id=$1`, clipID).Scan(&archivedAt); err != nil || archivedAt != nil {
		t.Fatalf("failed force transaction archived clip: archived_at=%v err=%v", archivedAt, err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET archived_at=now() WHERE id=$1`, projectID); err != nil {
		t.Fatal(err)
	}
	if err := storage.Execute(ctx, dbc, plan, "safety-test", true, time.Hour, false); err != nil {
		t.Fatalf("force delete after project archive: %v", err)
	}
	if err := dbc.Pool.QueryRow(ctx, `SELECT archived_at FROM clips WHERE id=$1`, clipID).Scan(&archivedAt); err != nil || archivedAt == nil {
		t.Fatalf("force did not archive the clip: archived_at=%v err=%v", archivedAt, err)
	}
	var deletionID uuid.UUID
	if err := dbc.Pool.QueryRow(ctx, `SELECT id FROM storage_deletions WHERE target_kind='channel' AND target_id=$1 ORDER BY created_at DESC LIMIT 1`, channelID).Scan(&deletionID); err != nil {
		t.Fatal(err)
	}
	// Keep an active reference, pause planning, and make sure an unrelated
	// review note does not wait for that planning to finish.
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET archived_at=NULL WHERE id=$1`, projectID); err != nil {
		t.Fatal(err)
	}
	lock, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	var lockPID int
	if err := lock.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&lockPID); err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec(ctx, `LOCK TABLE clips IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	type purgeResult struct {
		done int
		err  error
	}
	purgeDone := make(chan purgeResult, 1)
	go func() {
		done, err := storage.PurgeDue(ctx, dbc, time.Now().Add(2*time.Hour), root)
		purgeDone <- purgeResult{done, err}
	}()
	waitCtx, cancelWait := context.WithTimeout(ctx, 10*time.Second)
	defer cancelWait()
	for {
		var waiting bool
		if err := dbc.Pool.QueryRow(waitCtx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`, lockPID).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case <-waitCtx.Done():
			t.Fatal("purge did not reach the blocked planning phase")
		case <-time.After(20 * time.Millisecond):
		}
	}
	updateCtx, cancelUpdate := context.WithTimeout(ctx, 2*time.Second)
	_, err = dbc.Pool.Exec(updateCtx, `UPDATE stitch_projects SET review_note='review during purge' WHERE id=$1`, projectID)
	cancelUpdate()
	if err != nil {
		t.Fatalf("review update blocked by purge planning: %v", err)
	}
	if err := lock.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	result := <-purgeDone
	if result.err == nil || result.done != 0 {
		t.Fatalf("purge with a late Stitch reference = %d, %v", result.done, result.err)
	}
	var queueError string
	if err := dbc.Pool.QueryRow(ctx, `SELECT COALESCE(max(last_error),'') FROM storage_cleanup_items WHERE deletion_id=$1`, deletionID).Scan(&queueError); err != nil || queueError == "" {
		t.Fatalf("blocked channel should report its reason: %q, %v", queueError, err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("referenced file %s missing: %v", path, err)
		}
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE stitch_projects SET archived_at=now() WHERE id=$1`, projectID); err != nil {
		t.Fatal(err)
	}

	if err := storage.SetProtected(ctx, dbc, storage.Video, uuid.UUID(videoIDs[0].Bytes), true); err != nil {
		t.Fatal(err)
	}
	if done, err := storage.PurgeDue(ctx, dbc, time.Now().Add(2*time.Hour), root); done != 0 {
		t.Fatalf("purge after late protection = %d, %v", done, err)
	}
	var status string
	if err := dbc.Pool.QueryRow(ctx, `SELECT status FROM storage_deletions WHERE id=$1`, deletionID).Scan(&status); err != nil || status != "blocked" {
		t.Fatalf("late protected deletion status=%q err=%v", status, err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("late protected file %s missing: %v", path, err)
		}
	}
	if err := storage.SetProtected(ctx, dbc, storage.Video, uuid.UUID(videoIDs[0].Bytes), false); err != nil {
		t.Fatal(err)
	}
	if err := storage.Restore(ctx, dbc, storage.Video, uuid.UUID(videoIDs[0].Bytes)); err != nil {
		t.Fatalf("restore scheduled child video: %v", err)
	}
	newVideo := insertCreatorTestVideo(t, dbc, user, channels[0], "new video after schedule", 30, 7)
	newDir := filepath.Join(root, uuid.UUID(newVideo.Bytes).String())
	if err := os.MkdirAll(newDir, 0700); err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(newDir, "source.mp4")
	if err := os.WriteFile(newPath, []byte("new media"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, `UPDATE videos SET video_path=$2 WHERE id=$1`, newVideo, newPath); err != nil {
		t.Fatal(err)
	}
	if done, err := storage.PurgeDue(ctx, dbc, time.Now().Add(3*time.Hour), root); done != 0 {
		t.Fatalf("purge with restored/new live children = %d, %v; want blocked", done, err)
	}
	for _, id := range []pgtype.UUID{videoIDs[0], videoIDs[1], newVideo} {
		var count int
		if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM videos WHERE id=$1`, id).Scan(&count); err != nil || count != 1 {
			t.Fatalf("active/restored video %s count=%d err=%v", id, count, err)
		}
	}
	for _, path := range append(paths, newPath) {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("active/restored media %s was removed: %v", path, err)
		}
	}
}

func hasStorageBlocker(blockers []storage.Blocker, kind, id string) bool {
	for _, blocker := range blockers {
		if blocker.Kind == kind && blocker.ID == id {
			return true
		}
	}
	return false
}

func assertStorageUnchanged(t *testing.T, ctx context.Context, dbc *db.DatabaseConnection, channel pgtype.UUID, videos []pgtype.UUID, clip pgtype.UUID, paths []string) {
	t.Helper()
	var deleted *time.Time
	if err := dbc.Pool.QueryRow(ctx, `SELECT deleted_at FROM channels WHERE id=$1`, channel).Scan(&deleted); err != nil || deleted != nil {
		t.Fatalf("channel changed during dry-run/refusal: deleted_at=%v err=%v", deleted, err)
	}
	for _, id := range videos {
		if err := dbc.Pool.QueryRow(ctx, `SELECT deleted_at FROM videos WHERE id=$1`, id).Scan(&deleted); err != nil || deleted != nil {
			t.Fatalf("video %s changed during dry-run/refusal: deleted_at=%v err=%v", id, deleted, err)
		}
	}
	var archived *time.Time
	if err := dbc.Pool.QueryRow(ctx, `SELECT archived_at FROM clips WHERE id=$1`, clip).Scan(&archived); err != nil || archived != nil {
		t.Fatalf("clip changed during dry-run/refusal: archived_at=%v err=%v", archived, err)
	}
	var count int
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM storage_deletions WHERE target_id=$1`, channel).Scan(&count); err != nil || count != 0 {
		t.Fatalf("audit rows during dry-run/refusal=%d err=%v", count, err)
	}
	if err := dbc.Pool.QueryRow(ctx, `SELECT count(*) FROM video_transcripts WHERE video_id=ANY($1::uuid[])`, videos).Scan(&count); err != nil || count != 1 {
		t.Fatalf("transcript rows during dry-run/refusal=%d err=%v", count, err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("file changed during dry-run/refusal %s: %v", path, err)
		}
	}
}
