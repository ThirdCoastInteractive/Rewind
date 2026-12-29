//go:build integration

package integration

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestDownloadRestartPreservesRetryBudget(t *testing.T) {
	ctx := context.Background()
	dbc, owner, _ := stitchRenderDedupeDB(t, ctx)
	q := dbc.Queries(ctx)
	id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := dbc.Exec(ctx, `INSERT INTO download_jobs(id,url,archived_by,status,attempts) VALUES($1,$2,$3,'processing',5)`, id, "https://example.test/"+id.String(), owner); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		if err := q.RecoverStuckDownloadJobs(ctx); err != nil {
			t.Fatal(err)
		}
		job, err := q.DequeueDownloadJob(ctx)
		if err != nil || job.ID != id || job.Attempts != 5 || job.Status != db.JobStatusProcessing {
			t.Fatalf("restart %d: job=%+v err=%v", i, job, err)
		}
	}
	if _, err := dbc.Exec(ctx, `UPDATE download_jobs SET status='failed' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err := q.RecoverStuckDownloadJobs(ctx); err != nil {
		t.Fatal(err)
	}
	job, err := q.GetDownloadJobByID(ctx, id)
	if err != nil || job.Status != db.JobStatusFailed || job.Attempts != 5 {
		t.Fatalf("actual failure was reset: job=%+v err=%v", job, err)
	}
}
