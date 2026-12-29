package main

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestFailedExportAlignmentReleasesQueuedExports(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool := workerTestPool(t, ctx, 2)
	q := db.New(pool)
	video, align := insertPipelineJob(t, ctx, pool, "align_words", "processing", 40, true)
	start, end := 4.0, 6.0
	align.RangeStart, align.RangeEnd = &start, &end
	if _, err := pool.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues) VALUES($1,'en','json','words','','[]')`, video); err != nil {
		t.Fatal(err)
	}
	exports := []pgtype.UUID{uuidValue(t), uuidValue(t)}
	for _, id := range exports {
		if _, err := pool.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,status,stage,hold_reason,depends_on)
			SELECT $1,id,'queued','held','word timing',$2 FROM users WHERE user_name='ml-worker-fixture'`, id, align.ID); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := finishOwnedJobWithDependents(ctx, q, align, &db.FinishMLJobParams{ID: align.ID, LeaseToken: align.LeaseToken, Status: "failed", LastError: "word time missing"}); err != nil || n != 1 {
		t.Fatalf("finish failed: %d, %v", n, err)
	}
	var released int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM stitch_jobs WHERE id=ANY($1) AND status='queued' AND stage='' AND depends_on IS NULL AND hold_reason=''", exports).Scan(&released); err != nil || released != 2 {
		t.Fatalf("released %d exports, %v", released, err)
	}
	var repairs int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM ml_jobs WHERE video_id=$1 AND kind='transcribe' AND repair_transcript", video).Scan(&repairs); err != nil || repairs != 0 {
		t.Fatalf("passage repairs %d, %v", repairs, err)
	}
}
