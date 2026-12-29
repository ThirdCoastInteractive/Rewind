//go:build integration

package exportq

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestPostgresAgentRetryAttention(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := exportQueueDB(t, ctx)
	svc := New(dbc.Pool, nil)
	actor := Actor{Kind: "bot", ID: "retry-test", UserID: owner.String()}
	for i, state := range []string{"error", "queued"} {
		id := uuid.NewString()
		rev := int64(i + 1)
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,project_revision,title,status,render_kind,segments,global_filters,document_snapshot)
    VALUES($1,$2,$3,$4,'test retry',$5,'export','[]','[]','{}')`, id, owner, project, rev, state); err != nil {
			t.Fatal(err)
		}
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_export_attempts(project_id,project_revision,failure_class,attempts,status) VALUES($1,$2,'timing',3,'needs_attention')`, project, rev); err != nil {
			t.Fatal(err)
		}
		req := IDsRequest{IDs: []string{id}}
		if _, err := svc.Retry(ctx, actor, req); !errors.Is(err, ErrRetryReason) {
			t.Fatalf("reason required: %v", err)
		}
		req.Reason = "timing policy updated"
		foreign := actor
		foreign.UserID = uuid.NewString()
		if _, err := svc.Retry(ctx, foreign, req); !errors.Is(err, ErrForbidden) {
			t.Fatalf("foreign retry: %v", err)
		}
		req.DryRun = true
		if r, err := svc.Retry(ctx, actor, req); err != nil || r.Requeued != 1 {
			t.Fatalf("preview %v: %v", r, err)
		}
		var pending bool
		if err := dbc.QueryRow(ctx, "SELECT status='needs_attention' FROM stitch_export_attempts WHERE project_id=$1 AND project_revision=$2", project, rev).Scan(&pending); err != nil || !pending {
			t.Fatalf("preview changed state: %v", err)
		}
		req.DryRun = false
		if r, err := svc.Retry(ctx, actor, req); err != nil || r.Requeued != 1 {
			t.Fatalf("retry %v: %v", r, err)
		}
		var resumed bool
		if err := dbc.QueryRow(ctx, `SELECT j.status='queued' AND a.status='open' AND a.attempts=0 AND a.person_reason=$2 FROM stitch_jobs j JOIN stitch_export_attempts a USING(project_id,project_revision) WHERE j.id=$1`, id, req.Reason).Scan(&resumed); err != nil || !resumed {
			t.Fatalf("did not resume %s: %v", state, err)
		}
		if _, err := svc.Retry(ctx, actor, req); !errors.Is(err, ErrInvalid) {
			t.Fatalf("duplicate retry: %v", err)
		}
	}
}
