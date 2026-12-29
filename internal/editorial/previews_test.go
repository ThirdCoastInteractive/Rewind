package editorial

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

func TestPreviewFailureRedaction(t *testing.T) {
	for _, message := range []string{"fetch https://example.invalid?a=private-data", "Authorization: Bearer private-data", "input /audio?token=private-data", "api_key=private-data"} {
		if got := previewFailure(errors.New(message)); strings.Contains(got, "private-data") {
			t.Fatal("leaked private preview metadata")
		}
	}
}

func TestPreviewQueue(t *testing.T) {
	svc, a, v := editorialFixture(t)
	ctx := t.Context()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	// Keep the claim race independent from render workers in concurrently
	// running transport tests sharing this disposable database.
	schema := "preview_" + uuid.NewString()[:8]
	_, e := svc.DB.Exec(ctx, "CREATE SCHEMA "+schema)
	check(e)
	original := svc.DB
	defer func() { _, e := original.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); check(e) }()
	_, e = svc.DB.Exec(ctx, "CREATE TABLE "+schema+".editorial_previews (LIKE public.editorial_previews INCLUDING ALL)")
	check(e)
	cfg, e := pgxpool.ParseConfig(os.Getenv("REWIND_EDITORIAL_TEST_URL"))
	check(e)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	check(e)
	defer pool.Close()
	svc = &Service{DB: &db.DatabaseConnection{Pool: pool}}
	var p string
	d := stitch.Document{Version: 1, Width: 1920, Height: 1080, FPS: 30, Title: "Checking audio", Segments: []stitch.Segment{{Type: "video", ID: "story", VideoID: v, DurationUS: 30e6}}}
	check(pool.QueryRow(ctx, "INSERT INTO stitch_projects(created_by,title,document,editor_enabled,revision) VALUES($1,$2,$3,true,1) RETURNING id::text", a.User, d.Title, data(d)).Scan(&p))
	call := func(op string, in Input) M {
		t.Helper()
		out, e := svc.Run(ctx, a, op, in)
		check(e)
		return out
	}
	if out := call("get_project_preview", Input{Project: p}); out["status"] != "none" {
		t.Fatal(out)
	}
	in := Input{Project: p, Revision: 1, Key: "enqueue", Limit: 2}
	first := call("preview_project_contact_sheet", in)
	if first["total"] != 2 || first["available"] != 6 || first["next_offset"] != 2 || first["has_more"] != true {
		t.Fatal(first)
	}
	if call("preview_project_contact_sheet", in)["task_id"] != first["task_id"] {
		t.Fatal("duplicate enqueue")
	}
	in.Key = "second"
	second := call("preview_project_contact_sheet", in)
	in.Key = "third"
	third := call("preview_project_contact_sheet", in)
	tasks := make(chan *db.EditorialPreview, 3)
	errs := make(chan error, 3)
	for range 3 {
		go func() {
			task, e := claimPreview(ctx, svc.DB)
			if e != nil {
				errs <- e
			} else {
				tasks <- task
			}
		}()
	}
	claimed := map[string]*db.EditorialPreview{}
	for range 3 {
		select {
		case task := <-tasks:
			claimed[task.ID.String()] = task
		case err := <-errs:
			if !errors.Is(err, pgx.ErrNoRows) {
				t.Fatal(err)
			}
		}
	}
	if len(claimed) != 2 {
		t.Fatalf("expected two disjoint leases, got %d", len(claimed))
	}
	q := svc.DB.Queries(ctx)
	old := claimed[str(first["task_id"])]
	if old == nil {
		t.Fatal("first task not claimed")
	}
	_, e = pool.Exec(ctx, "UPDATE editorial_previews SET lease_until=now()-interval '1 second' WHERE id=$1", old.ID)
	check(e)
	recovered, e := claimPreview(ctx, svc.DB)
	check(e)
	if recovered.ID != old.ID || recovered.LeaseID == old.LeaseID {
		t.Fatal("lease not recovered")
	}
	_, e = q.EditorialPreviewCheckpoint(ctx, &db.EditorialPreviewCheckpointParams{TaskID: old.ID, LeaseID: old.LeaseID, Results: data([]M{}), Done: true})
	if !errors.Is(e, pgx.ErrNoRows) {
		t.Fatal("expired lease wrote a result", e)
	}
	cancel := func(task M) {
		t.Helper()
		x := Input{Project: p, Task: str(task["task_id"]), Revision: 1, Key: fmt.Sprintf("cancel-%v", task["task_id"])}
		if out := call("cancel_project_preview", x); out["status"] != "cancelled" {
			t.Fatal(out)
		}
		if out := call("cancel_project_preview", x); out["status"] != "cancelled" {
			t.Fatal(out)
		}
	}
	cancel(second)
	cancel(third)
	started, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		processPreview(ctx, svc.DB, recovered, func(c context.Context, _ *db.EditorialPreview, _ Range) (M, error) {
			close(started)
			<-c.Done()
			return nil, c.Err()
		})
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("renderer did not start")
	}
	cancel(first)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation failed to interrupt render")
	}
	if out := call("get_project_preview", Input{Project: p, Task: old.ID.String()}); out["status"] != "cancelled" || out["completed"] != 0 {
		t.Fatal(out)
	}
	in.Key = "stale"
	task := call("get_review_audio_batch", in)
	_, e = pool.Exec(ctx, "UPDATE stitch_projects SET revision=2 WHERE id=$1", id(p))
	check(e)
	stale, e := claimPreview(ctx, svc.DB)
	check(e)
	processPreview(ctx, svc.DB, stale, func(context.Context, *db.EditorialPreview, Range) (M, error) {
		t.Fatal("rendered stale project")
		return nil, nil
	})
	if out := call("get_project_preview", Input{Project: p, Task: str(task["task_id"])}); out["status"] != "failed" {
		t.Fatal(out)
	}
}
