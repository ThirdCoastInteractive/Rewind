//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestStitchRenderRequestDedupe(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := stitchRenderDedupeDB(t, ctx)
	video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,duration_seconds) VALUES($1,$2,$3,'render fixture',20)`, video, "stitch-render-test-"+video.String(), owner); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO video_transcripts(video_id,lang,format,text,raw,cues,search)
		VALUES($1,'en','vtt','fixture','', '[{"start":0,"end":1,"text":"fixture","words":[{"text":"fixture","w":"fixture","start":0,"end":1}]}]'::jsonb,to_tsvector('simple','fixture'))`, video); err != nil {
		t.Fatal(err)
	}
	legacy, _ := json.Marshal([]map[string]any{{"type": "video", "video_id": video.String(), "start_ts": 0, "end_ts": 20, "duration": 20}})
	tx, err := dbc.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = stitch.InitializeFromLegacy(ctx, tx, owner, project, "Queue fixture", "mp4", "high", legacy, []byte("[]")); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	store := stitch.NewStore(dbc)
	if _, err = store.Enable(ctx, owner, project); err != nil {
		t.Fatal(err)
	}
	frame := func(key string, at int64) stitch.RenderJob {
		t.Helper()
		job, err := store.QueueFrame(ctx, owner, project, 0, key, stitch.RenderOptions{Format: "png", Quality: "high", CaptionMode: "none", FrameTimeUS: at})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	f1, f2, f1retry := frame("frame-a", 1_000_000), frame("frame-b", 2_000_000), frame("frame-c", 1_000_000)
	if f1.ID == f2.ID || f1.ID != f1retry.ID {
		t.Fatalf("frame dedupe: %s %s %s", f1.ID, f2.ID, f1retry.ID)
	}

	export := func(key string, quality string) stitch.RenderJob {
		t.Helper()
		job, err := store.QueueExport(ctx, owner, project, 0, key, stitch.RenderOptions{Format: "mp4", Quality: quality, CaptionMode: "none", Scope: "all"})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	e1, e2 := export("export-a", "high"), export("export-b", "max")
	if e1.ID == e2.ID {
		t.Fatalf("different export settings reused one job: %s", e1.ID)
	}
	e1Retry := export("export-a-retry", "high")
	if e1.ID != e1Retry.ID {
		t.Fatalf("same export settings created %s, want %s", e1Retry.ID, e1.ID)
	}
	censoredOptions := func(allow string) stitch.RenderOptions {
		return stitch.RenderOptions{
			Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all",
			Censor: &censor.Options{Enabled: true, Mode: "silence", PadMS: 50, Allow: allow},
		}
	}
	censoredA, err := store.QueueExport(ctx, owner, project, 0, "export-censor-a", censoredOptions(""))
	if err != nil {
		t.Fatal(err)
	}
	censoredRetry, err := store.QueueExport(ctx, owner, project, 0, "export-censor-retry", censoredOptions(""))
	if err != nil {
		t.Fatal(err)
	}
	censoredChanged, err := store.QueueExport(ctx, owner, project, 0, "export-censor-allow", censoredOptions("shit"))
	if err != nil {
		t.Fatal(err)
	}
	if censoredA.ID != censoredRetry.ID || censoredA.ID == censoredChanged.ID {
		t.Fatalf("censor setting dedupe: same=%s retry=%s changed allow=%s", censoredA.ID, censoredRetry.ID, censoredChanged.ID)
	}
	readyFile, err := os.CreateTemp(t.TempDir(), "ready-export-*.mp4")
	if err != nil {
		t.Fatal(err)
	}
	readyPath := readyFile.Name()
	if err = readyFile.Close(); err != nil {
		t.Fatal(err)
	}
	// New cuts inherit source censor requirements. A reusable ready asset
	// must carry current timing and successful audio verification.
	if _, err = dbc.Exec(ctx, `UPDATE stitch_jobs SET status='ready',file_path=$2,
		censor_result=jsonb_build_object('timing_version',$3::text,'status','ok',
			'audio_verification',jsonb_build_object('method',$4::text))
		WHERE id=$1`, e1.ID, readyPath, censor.TimingVersion, censor.AudioVerificationMethod); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Exec(ctx, `INSERT INTO stitch_jobs(created_by,title,format,quality,segments,global_filters,project_id,export_operation_key,render_kind,project_revision,document_snapshot,render_options,render_request_hash,status,file_path,censor_result) SELECT created_by,title,format,quality,segments,global_filters,project_id,$2,render_kind,project_revision,document_snapshot,render_options,render_request_hash,'ready',$3,censor_result FROM stitch_jobs WHERE id=$1`, e1.ID, "export-a-missing-file", readyPath+".missing"); err != nil {
		t.Fatal(err)
	}
	e1ReadyRetry := export("export-a-ready-retry", "high")
	if e1.ID != e1ReadyRetry.ID || e1ReadyRetry.Status != "ready" || e1ReadyRetry.FilePath != readyPath {
		t.Fatalf("ready same-settings re-export returned %#v, want existing %s", e1ReadyRetry, e1.ID)
	}
	freshReadyRetry, err := store.QueueExportFresh(ctx, owner, project, 0, "export-a-fresh-ready-retry", stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
	if err != nil || !freshReadyRetry.ID.Valid || freshReadyRetry.ID == e1.ID || freshReadyRetry.Status != "queued" {
		t.Fatalf("explicit fresh export reused ready job: job=%+v err=%v", freshReadyRetry, err)
	}
	freshReplay, err := store.QueueExportFresh(ctx, owner, project, 0, "export-a-fresh-ready-retry", stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
	if err != nil || freshReplay.ID != freshReadyRetry.ID {
		t.Fatalf("fresh operation-key replay changed job: first=%s replay=%s err=%v", freshReadyRetry.ID, freshReplay.ID, err)
	}
	if _, err = dbc.Exec(ctx, `UPDATE stitch_jobs SET status='error',superseded_at=NOW() WHERE id=$1`, freshReadyRetry.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Exec(ctx, `UPDATE stitch_jobs SET superseded_at=NOW(),file_deleted_at=NOW(),file_path='' WHERE id=$1`, e1.ID); err != nil {
		t.Fatal(err)
	}
	retiredReplay, err := store.QueueExport(ctx, owner, project, 0, "export-a", stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
	if err != nil || retiredReplay.ID != e1.ID || !retiredReplay.Superseded || retiredReplay.AssetURL != "" {
		t.Fatalf("exact retired operation replay=%+v err=%v", retiredReplay, err)
	}
	newAfterRetirement, err := store.QueueExport(ctx, owner, project, 0, "export-a-after-retirement", stitch.RenderOptions{Format: "mp4", Quality: "high", CaptionMode: "none", Scope: "all"})
	if err != nil || newAfterRetirement.ID == e1.ID || newAfterRetirement.Superseded {
		t.Fatalf("new operation reused retired export: job=%+v err=%v", newAfterRetirement, err)
	}

	// Independent operation keys arriving together still collapse to one queued
	// render request, exercising the transactional advisory lock path.
	const callers = 6
	var wg sync.WaitGroup
	ids := make(chan pgtype.UUID, callers)
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			job, err := store.QueueFrame(ctx, owner, project, 0, fmt.Sprintf("frame-concurrent-%d", i), stitch.RenderOptions{Format: "png", Quality: "high", CaptionMode: "none", FrameTimeUS: 3_000_000})
			if err != nil {
				errs <- err
				return
			}
			ids <- job.ID
		}(i)
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	var chosen pgtype.UUID
	for id := range ids {
		if !chosen.Valid {
			chosen = id
			continue
		}
		if id != chosen {
			t.Fatalf("concurrent equal requests produced %s and %s", chosen, id)
		}
	}
}

func stitchRenderDedupeDB(t *testing.T, ctx context.Context) (*db.DatabaseConnection, pgtype.UUID, pgtype.UUID) {
	t.Helper()
	dbc, _ := creatorTestDB(t)
	owner, project := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, "INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)", owner, owner.String(), owner.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, "INSERT INTO stitch_projects(id,created_by,title,segments,global_filters) VALUES($1,$2,'Queue fixture','[]','[]')", project, owner); err != nil {
		t.Fatal(err)
	}
	return dbc, owner, project
}
