//go:build integration

package integration

import (
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestListRecentMLJobsRanksTopHundredAndKeepsDependencyReason(t *testing.T) {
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
	type fixture struct {
		id             pgtype.UUID
		status         string
		kind           string
		priority       int32
		duration       *int32
		createdAt      time.Time
		updatedAt      time.Time
		statusOrder    int
		durationOrder  int
	}
	statuses := []string{"processing", "queued", "retry_wait", "waiting_model", "waiting_assets", "paused", "succeeded", "failed"}
	durations := []*int32{nil, int32Ptr(5400), int32Ptr(5401), int32Ptr(14400), int32Ptr(14401)}
	base := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	fixtures := make([]fixture, 0, 114)
	for i := 0; i < 112; i++ {
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		video := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		status := statuses[i%len(statuses)]
		priority := int32((i * 17) % 75)
		duration := durations[i%len(durations)]
		createdAt := base.Add(time.Duration(i%13) * time.Minute)
		updatedAt := base.Add(time.Duration(i%7) * time.Hour)
		kind := "transcribe"
		waitReason := "stored wait reason"
		inputHash := "source"
		if i == 0 {
			// The selected queued job exercises the live dependency reason path.
			status, priority, duration = "queued", 1, int32Ptr(0)
			kind = "voice_match"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,duration_seconds) VALUES($1,$2,$3,$4,$5)`, video, video.String(), user, "page fixture "+id.String(), duration); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status,priority,input_hash,wait_reason,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, id, video, kind, status, priority, inputHash, waitReason, createdAt, updatedAt); err != nil {
			t.Fatal(err)
		}
		fixtures = append(fixtures, fixture{
			id: id, status: status, kind: kind, priority: priority, duration: duration,
			createdAt: createdAt, updatedAt: updatedAt,
			statusOrder: recentMLJobStatusOrder(status), durationOrder: recentMLJobDurationOrder(duration),
		})
		if i == 0 {
			// A pending upstream job makes the selected voice-match wait reason explicit.
			upstreamID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
			upstreamCreated := createdAt.Add(-time.Second)
			if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(id,video_id,kind,status,priority,input_hash,created_at,updated_at) VALUES($1,$2,'diarize','queued',0,$3,$4,$4)`, upstreamID, video, inputHash, upstreamCreated); err != nil {
				t.Fatal(err)
			}
			fixtures = append(fixtures, fixture{
				id: upstreamID, status: "queued", kind: "diarize", priority: 0,
				duration: duration, createdAt: upstreamCreated, updatedAt: upstreamCreated,
				statusOrder: recentMLJobStatusOrder("queued"), durationOrder: recentMLJobDurationOrder(duration),
			})
		}
	}

	// A cancelled row must not displace an active row from the 100-row page.
	cancelledVideo := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := tx.Exec(ctx, `INSERT INTO videos(id,src,archived_by,title,duration_seconds) VALUES($1,$2,$3,'cancelled page fixture',0)`, cancelledVideo, cancelledVideo.String(), user); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ml_jobs(video_id,kind,status,priority) VALUES($1,'transcribe','cancelled',0)`, cancelledVideo); err != nil {
		t.Fatal(err)
	}

	sort.Slice(fixtures, func(i, j int) bool {
		a, b := fixtures[i], fixtures[j]
		if a.statusOrder != b.statusOrder {
			return a.statusOrder < b.statusOrder
		}
		if a.durationOrder != b.durationOrder {
			return a.durationOrder < b.durationOrder
		}
		if a.priority != b.priority {
			return a.priority < b.priority
		}
		if a.priority <= 40 && !a.updatedAt.Equal(b.updatedAt) {
			return a.updatedAt.After(b.updatedAt)
		}
		if !a.createdAt.Equal(b.createdAt) {
			return a.createdAt.Before(b.createdAt)
		}
		return uuid.UUID(a.id.Bytes).String() < uuid.UUID(b.id.Bytes).String()
	})

	rows, err := db.New(tx).ListRecentMLJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 100 {
		t.Fatalf("ListRecentMLJobs returned %d rows, want 100", len(rows))
	}
	for i, row := range rows {
		if got, want := row.ID.String(), uuid.UUID(fixtures[i].id.Bytes).String(); got != want {
			t.Fatalf("row %d id %s, want %s", i, got, want)
		}
	}
	for _, row := range rows {
		if row.Kind == "voice_match" {
			if row.WaitReason != "dependency:diarize" {
				t.Fatalf("computed dependency reason was %q; want dependency:diarize", row.WaitReason)
			}
			return
		}
	}
	t.Fatal("selected voice_match fixture missing from the first 100 rows")
}

func int32Ptr(value int32) *int32 { return &value }

func recentMLJobStatusOrder(status string) int {
	switch status {
	case "processing":
		return 0
	case "queued":
		return 1
	case "retry_wait":
		return 2
	case "waiting_model":
		return 3
	case "waiting_assets":
		return 4
	case "paused":
		return 5
	default:
		return 6
	}
}

func recentMLJobDurationOrder(duration *int32) int {
	if duration == nil || *duration <= 5400 {
		return 0
	}
	if *duration <= 14400 {
		return 1
	}
	return 2
}
