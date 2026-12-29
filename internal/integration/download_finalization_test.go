//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/ingest"
)

func TestDownloadFinalizationIgnoresAssetParents(t *testing.T) {
	ctx := context.Background()
	dbc, owner, _ := stitchRenderDedupeDB(t, ctx)
	q := dbc.Queries(ctx)
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	source := "https://x.com/fixture/status/" + uuid.NewString()
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,ingest_open,video_path) VALUES($1,$2,$3,'download fixture',true,'/fixture.mp4')`, video, source, owner); err != nil {
		t.Fatal(err)
	}
	asset, err := q.EnqueueAssetRegenerationJob(ctx, &db.EnqueueAssetRegenerationJobParams{VideoID: video})
	if err != nil {
		t.Fatal(err)
	}
	var scope string
	if err = dbc.QueryRow(ctx, `SELECT scope_key FROM ingest_jobs WHERE id=$1`, asset.IngestJobID).Scan(&scope); err != nil || scope != "all" {
		t.Fatalf("asset scope=%s err=%v", scope, err)
	}
	if _, err = q.DequeueIngestJob(ctx, &db.DequeueIngestJobParams{AssetJobs: true}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("asset claimed during capture: %v", err)
	}
	catchup, err := q.ListVideosForAssetCatchup(ctx, &db.ListVideosForAssetCatchupParams{RowLimit: 10})
	if err != nil || len(catchup) != 0 {
		t.Fatalf("catchup selected growing file: %v %v", catchup, err)
	}
	// Reproduce an older asset parent with no explicit scope and a succeeded child.
	if _, err = dbc.Exec(ctx, `UPDATE ingest_jobs SET asset_scope=NULL,status='succeeded',finished_at=now() WHERE id=$1`, asset.IngestJobID); err != nil {
		t.Fatal(err)
	}
	display, err := q.GetDownloadJobDisplay(ctx, asset.DownloadJobID)
	if err != nil || display.Kind != "assets" {
		t.Fatalf("asset parent mislabeled: %+v %v", display, err)
	}
	if _, err = dbc.Exec(ctx, `UPDATE ingest_jobs SET status='failed',last_error='seek sprite missing' WHERE id=$1`, asset.IngestJobID); err != nil {
		t.Fatal(err)
	}
	display, err = q.GetDownloadJobDisplay(ctx, asset.DownloadJobID)
	if err != nil || display.Status != db.JobStatusFailed || display.LastError == nil || *display.LastError != "seek sprite missing" {
		t.Fatalf("asset failure hidden: %+v %v", display, err)
	}
	actual, err := q.GetDownloadJobByID(ctx, asset.DownloadJobID)
	if err != nil || actual.Status != db.JobStatusSucceeded {
		t.Fatalf("display changed parent row: %+v %v", actual, err)
	}
	mediaID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Exec(ctx, `INSERT INTO download_jobs(id,url,archived_by,video_id,status,spool_dir,info_json_path) VALUES($1,$2,$3,$4,'succeeded','/spool/final','/spool/final/info.json')`, mediaID, source, owner, video); err != nil {
		t.Fatal(err)
	}
	media, err := q.GetDownloadJobByID(ctx, mediaID)
	if err != nil {
		t.Fatal(err)
	}
	recent, err := q.ListRecentDownloadJobs(ctx)
	if err != nil || len(recent) != 1 || recent[0].ID != mediaID {
		t.Fatalf("asset parent hid real download: %+v %v", recent, err)
	}
	final, err := ingest.EnqueueForDownload(ctx, q, media)
	if err != nil || final.DownloadJobID != mediaID {
		t.Fatalf("asset suppressed media ingest: %+v %v", final, err)
	}
	retry, err := ingest.EnqueueForDownload(ctx, q, media)
	if err != nil || retry.ID != final.ID {
		t.Fatalf("media retry duplicated: %+v %v", retry, err)
	}
	if _, err = dbc.Exec(ctx, `UPDATE videos SET ingest_open=false WHERE id=$1`, video); err != nil {
		t.Fatal(err)
	}
	asset, err = q.EnqueueAssetRegenerationJob(ctx, &db.EnqueueAssetRegenerationJobParams{VideoID: video})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := q.DequeueIngestJob(ctx, &db.DequeueIngestJobParams{AssetJobs: true})
	if err != nil || claimed.IngestJobID != asset.IngestJobID {
		t.Fatalf("closed video assets not claimed: %+v %v", claimed, err)
	}
}

func TestKickRecoverySeparatesMediaFromAssets(t *testing.T) {
	ctx := context.Background()
	dbc, owner, _ := stitchRenderDedupeDB(t, ctx)
	q := dbc.Queries(ctx)
	video, original, legacy := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	src := "https://kick.com/example/videos/" + uuid.NewString()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := dbc.Exec(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO videos(id,src,archived_by,title,media,video_path,file_hash,duration_seconds,playable_through)
        VALUES($1,$2,$3,'Interrupted DVR','file','/test.mp4','verified',12990,12990)`, video, src, owner)
	exec(`INSERT INTO download_jobs(id,url,archived_by,video_id,status,attempts,refresh,finish_partial,created_at)
          VALUES($1,$3,$4,$5,'succeeded',1,false,true,now()-interval '1 minute'),
                ($2,$3,$4,$5,'succeeded',0,true,false,now())`, original, legacy, src, owner, video)
	if _, err := q.EnqueueAssetRegenerationJob(ctx, &db.EnqueueAssetRegenerationJobParams{VideoID: video}); err != nil {
		t.Fatal(err)
	}
	recent, err := q.ListRecentDownloadJobs(ctx)
	if err != nil || len(recent) != 1 || recent[0].ID != original || recent[0].DuplicateCount != 1 {
		t.Fatalf("wrong job history %+v: %v", recent, err)
	}
	source, err := q.GetReusableDownloadJobForVideo(ctx, &db.GetReusableDownloadJobForVideoParams{VideoID: video, VideoSrc: src})
	if err != nil || source.ID != original {
		t.Fatalf("incorrect source %+v: %v", source, err)
	}
	retry := func(id pgtype.UUID, status db.JobStatus, want int64) {
		t.Helper()
		n, err := q.RetryDownloadJobIfStatus(ctx, &db.RetryDownloadJobIfStatusParams{ID: id, Status: status})
		if n != want || err != nil {
			t.Fatalf("retry %s affected %d rows, want %d, err=%v", status, n, want, err)
		}
	}
	retry(legacy, db.JobStatusSucceeded, 0)
	retry(original, db.JobStatusFailed, 0)
	// A metadata refresh queued by an older server used the URL as its key.
	exec(`INSERT INTO download_jobs(url,archived_by,status,refresh,dedupe_key) VALUES($1,$2,'queued',true,$1)`, src, owner)
	arg := &db.EnqueueDownloadJobOnceParams{URL: src, ArchivedBy: owner, ActiveOnly: true, ExtraArgs: []string{}}
	fresh, err := q.EnqueueDownloadJobOnce(ctx, arg)
	if err != nil || fresh.Reused || fresh.ID == original || fresh.ID == legacy {
		t.Fatalf("expected a new media download, got %+v err %v", fresh, err)
	}
	media, err := q.GetDownloadJobByID(ctx, fresh.ID)
	if err != nil || media.Refresh || media.Kind != "video" || media.Status != db.JobStatusQueued {
		t.Fatalf("media %+v: %v", media, err)
	}
	again, err := q.EnqueueDownloadJobOnce(ctx, arg)
	if err != nil || !again.Reused || again.ID != fresh.ID {
		t.Fatalf("repeat %+v: %v", again, err)
	}
	exec(`UPDATE download_jobs SET status='succeeded' WHERE id=$1`, fresh.ID)
	retry(original, db.JobStatusSucceeded, 1)
	retry(original, db.JobStatusSucceeded, 0)
	current, err := q.GetDownloadJobByID(ctx, original)
	if err != nil || current.FinishPartial || current.Status != db.JobStatusQueued {
		t.Fatalf("stale retry state %+v: %v", current, err)
	}
	playback := &db.UpdateRecoveredVideoPlaybackParams{ID: video, ExpectedPath: "/test.mp4", ExpectedHash: "stale", MeasuredSeconds: 46115.4}
	if n, err := q.UpdateRecoveredVideoPlayback(ctx, playback); err != nil || n != 0 {
		t.Fatalf("stale publication %d %v", n, err)
	}
	playback.ExpectedHash = "verified"
	if n, err := q.UpdateRecoveredVideoPlayback(ctx, playback); err != nil || n != 1 {
		t.Fatalf("publish playback %d %v", n, err)
	}
	v, err := q.GetVideoByID(ctx, video)
	if err != nil || v.PlayableThrough == nil || *v.PlayableThrough != 46115.4 || v.DurationSeconds == nil || *v.DurationSeconds != 46115 {
		t.Fatalf("playback bounds not updated: %v", err)
	}
}
