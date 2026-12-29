//go:build integration

package integration

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"thirdcoast.systems/rewind/internal/db"
)

func TestClipExportReuseChecksQualityAndRevision(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	newID := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	owner, video, clip := newID(), newID(), newID()
	run := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	run("INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", owner, owner.String())
	run("INSERT INTO videos(id,src,archived_by,title) VALUES($1,$2,$3,'fixture')", video, video.String(), owner)
	run("INSERT INTO clips(id,video_id,created_by,start_ts,end_ts,duration) VALUES($1,$2,$3,0,1,1)", clip, video, owner)
	const variant = "crop:detail@2"
	run(`INSERT INTO clip_exports(clip_id,created_by,variant,status,spec,file_path)
 SELECT $1,$2,$3,s::export_status,'{"quality":"high"}','fixture' FROM unnest(ARRAY['ready','queued']) s`, clip, owner, variant)
	lookup := func(quality string, wantMatch bool) {
		t.Helper()
		spec := []byte(`{"quality":"` + quality + `"}`)
		_, ready := q.FindReusableClipExport(ctx, &db.FindReusableClipExportParams{ClipID: clip, CreatedBy: owner, Variant: variant, Format: "mp4", Spec: spec})
		_, pending := q.FindOrCreatePendingClipExport(ctx, &db.FindOrCreatePendingClipExportParams{ClipID: clip, CreatedBy: owner, Variant: variant, Format: "mp4", Spec: spec})
		for _, err := range []error{ready, pending} {
			if (wantMatch && err != nil) || (!wantMatch && !errors.Is(err, pgx.ErrNoRows)) {
				t.Fatalf("quality %s match %v: %v", quality, wantMatch, err)
			}
		}
	}
	lookup("high", true)
	lookup("max", false)
	run("UPDATE clips SET updated_at=now()+interval '1 minute' WHERE id=$1", clip)
	lookup("high", false)
}

func TestDownloadLogCursorSurvivesNewLines(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	q := dbc.Queries(ctx)
	owner, job := uuid.New(), pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Pool.Exec(ctx, "INSERT INTO users(id,user_name,email,password) VALUES($1,$2,$2,'fixture')", owner, owner.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Pool.Exec(ctx, "INSERT INTO download_jobs(id,url,archived_by,status) VALUES($1,'https://example.test/logs',$2,'processing')", job, owner); err != nil {
		t.Fatal(err)
	}
	for _, msg := range []string{"oldest", "middle", "latest"} {
		if err := q.InsertYtdlpLog(ctx, &db.InsertYtdlpLogParams{JobID: job, Stream: db.LogStreamStdout, Message: msg}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := q.GetYtdlpLogsForJobSince(ctx, &db.GetYtdlpLogsForJobSinceParams{JobID: job, BatchSize: 2})
	if err != nil || len(first) != 2 || first[1].Message != "middle" {
		t.Fatalf("first batch: %v %v", first, err)
	}
	if err := q.InsertYtdlpLog(ctx, &db.InsertYtdlpLogParams{JobID: job, Stream: db.LogStreamStdout, Message: "streamed"}); err != nil {
		t.Fatal(err)
	}
	older, err := q.GetYtdlpLogsForJobPaginated(ctx, &db.GetYtdlpLogsForJobPaginatedParams{JobID: job, BeforeID: first[1].ID, PageLimit: 2})
	if err != nil || len(older) != 1 || older[0].Message != "oldest" {
		t.Fatalf("older: %v %v", older, err)
	}
	newer, err := q.GetYtdlpLogsForJobSince(ctx, &db.GetYtdlpLogsForJobSinceParams{JobID: job, AfterID: first[1].ID, BatchSize: 2})
	if err != nil || len(newer) != 2 || newer[0].Message != "latest" || newer[1].Message != "streamed" {
		t.Fatalf("newer: %v %v", newer, err)
	}
}
