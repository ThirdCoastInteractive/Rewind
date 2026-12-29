//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/exportq"
)

func TestExportQueueListPaginatesAccessibleJobsInClaimOrder(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := stitchRenderDedupeDB(t, ctx)
	svc := exportq.New(dbc.Pool, nil)
	actor := exportq.Actor{Kind: "human", ID: owner.String(), UserID: owner.String(), Name: "fixture"}
	ids := make([]string, 0, 260)
	for i := 0; i < 260; i++ {
		id := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		status := "queued"
		priority := 100
		if i < 3 {
			status = "processing"
		} else if i >= 143 {
			status = "ready"
		}
		if i >= 3 && i < 23 {
			priority = 10
		}
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,$4,$5,$6,$7,'[]','[]','{}')`, id, owner, project, "queue-"+id.String(), status, priority, queueRenderKind(i)); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id.String())
	}
	cursor := ""
	seen := map[string]bool{}
	ordered := []exportq.Job{}
	for pages := 0; pages < 20; pages++ {
		res, err := svc.List(ctx, actor, exportq.ListOptions{PageSize: 19, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range res.Jobs {
			if seen[j.ID] {
				t.Fatalf("duplicate job %s", j.ID)
			}
			seen[j.ID] = true
			ordered = append(ordered, j)
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	if len(seen) != 260 {
		t.Fatalf("received %d jobs, want 260", len(seen))
	}
	for i := 0; i < 3; i++ {
		if ordered[i].Status != "processing" {
			t.Fatalf("job %d status=%s, processing jobs must lead", i, ordered[i].Status)
		}
	}
	for i := 3; i < 23; i++ {
		if ordered[i].Priority != 10 {
			t.Fatalf("job %d priority=%d, high-priority queue rows must precede normal rows", i, ordered[i].Priority)
		}
	}
}

func queueRenderKind(i int) string {
	if i >= 3 && i < 43 {
		return "frame"
	}
	return "export"
}

func TestExportQueueReorderClaimsTopAndBotBulkIsAtomic(t *testing.T) {
	ctx := context.Background()
	dbc, owner, project := stitchRenderDedupeDB(t, ctx)
	svc := exportq.New(dbc.Pool, nil)
	actor := exportq.Actor{Kind: "human", ID: owner.String(), UserID: owner.String()}
	ids := make([]pgtype.UUID, 4)
	for i := range ids {
		ids[i] = pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if _, err := dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,render_kind,segments,global_filters,document_snapshot,created_at) VALUES($1,$2,$3,'queue','queued',100,'export','[]','[]','{}',$4)`, ids[i], owner, project, time.Now().Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Reorder(ctx, actor, exportq.ReorderRequest{ID: ids[3].String(), ToTop: true}); err != nil {
		t.Fatal(err)
	}
	lockedBy := "integration"
	claimed, err := dbc.Queries(ctx).FindAndLockPendingStitchJob(ctx, &lockedBy)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID.String() != ids[3].String() {
		t.Fatalf("claimed %s, want moved job %s", claimed.ID.String(), ids[3].String())
	}
	other := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Exec(ctx, `INSERT INTO users(id,user_name,email,password,enabled) VALUES($1,$2,$3,'fixture',true)`, other, other.String(), other.String()+"@test"); err != nil {
		t.Fatal(err)
	}
	foreign := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if _, err = dbc.Exec(ctx, `INSERT INTO stitch_jobs(id,created_by,project_id,title,status,priority,render_kind,segments,global_filters,document_snapshot) VALUES($1,$2,$3,'foreign','queued',100,'frame','[]','[]','{}')`, foreign, other, project); err != nil {
		t.Fatal(err)
	}
	bot := exportq.Actor{Kind: "bot", ID: "bot-token", UserID: owner.String()}
	if _, err = svc.SetPriority(ctx, bot, exportq.PriorityRequest{IDs: []string{ids[0].String(), foreign.String()}, Tier: "high"}); !errors.Is(err, exportq.ErrForbidden) {
		t.Fatalf("mixed bot priority error=%v, want forbidden", err)
	}
	var pri int
	if err = dbc.QueryRow(ctx, "SELECT priority FROM stitch_jobs WHERE id=$1", ids[0]).Scan(&pri); err != nil {
		t.Fatal(err)
	}
	if pri != 100 {
		t.Fatalf("mixed forbidden batch partially updated owner job to %d", pri)
	}
}
