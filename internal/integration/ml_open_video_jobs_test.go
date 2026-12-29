//go:build integration

package integration

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestListOpenVideoJobsRanksWinnersBeforeLoadingDependencyReason(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	tx, err := dbc.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	user := insertQueueTestUser(t, ctx, tx)
	if _, err := tx.Exec(ctx, `INSERT INTO runtime_settings(key,value) VALUES('diarize.model','"nemotron-3"') ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2024, 2, 3, 4, 5, 6, 0, time.UTC)
	newVideo := func(title string) pgtype.UUID {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := tx.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,duration_seconds) VALUES($1,$2,$3,$4,120)`, id, id.String(), user, title); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insertJob := func(video pgtype.UUID, kind, status string, priority int32, updated time.Time, waitReason string) pgtype.UUID {
		t.Helper()
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status,priority,input_hash,wait_reason,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, id, video, kind, status, priority, id.String(), waitReason, base, updated); err != nil {
			t.Fatal(err)
		}
		return id
	}

	// Active jobs outrank newer history for their kind.
	activeVideo := newVideo("active winner")
	activeID := insertJob(activeVideo, "transcribe", "queued", 5, base, "saved reason")
	insertJob(activeVideo, "transcribe", "succeeded", 5, base.Add(time.Hour), "")
	insertJob(activeVideo, "clip_judgment", "cancelled", 5, base.Add(time.Hour), "")
	insertJob(activeVideo, "refine_boundaries", "superseded", 5, base.Add(time.Hour), "")

	// A video is open because one job is below 200; other kinds still select
	// their active winner regardless of that winner's priority.
	priorityVideo := newVideo("priority boundary")
	insertJob(priorityVideo, "transcribe", "queued", 5, base, "")
	diarizeID := insertJob(priorityVideo, "diarize", "queued", 250, base, "")
	insertJob(priorityVideo, "diarize", "succeeded", 5, base.Add(time.Hour), "")

	// Dependency reason must be evaluated for the selected active winner, after
	// historical same-kind rows have been discarded.
	dependencyVideo := newVideo("dependency winner")
	insertJob(dependencyVideo, "transcribe", "queued", 5, base, "")
	insertJob(dependencyVideo, "diarize", "queued", 5, base, "")
	voiceID := insertJob(dependencyVideo, "voice_match", "queued", 5, base, "stored dependency")
	insertJob(dependencyVideo, "voice_match", "succeeded", 5, base.Add(time.Hour), "")

	closedVideo := newVideo("closed video")
	insertJob(closedVideo, "transcribe", "succeeded", 5, base, "")

	rows, err := db.New(tx).ListOpenVideoJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]*db.ListRecentMLJobsRow, len(rows))
	for _, row := range rows {
		byID[row.ID.String()] = row
	}
	for _, id := range []pgtype.UUID{activeID, diarizeID, voiceID} {
		if _, ok := byID[id.String()]; !ok {
			t.Fatalf("selected winner %s missing from ListOpenVideoJobs", id.String())
		}
	}
	if _, ok := byID[closedVideo.String()]; ok {
		t.Fatal("video without active priority below 200 was included")
	}
	if len(rows) != 6 {
		t.Fatalf("ListOpenVideoJobs returned %d rows, want 6 winners", len(rows))
	}
	if got := byID[voiceID.String()].WaitReason; got != "dependency:diarize" {
		t.Fatalf("voice_match wait reason is %q, want dependency:diarize", got)
	}
}
