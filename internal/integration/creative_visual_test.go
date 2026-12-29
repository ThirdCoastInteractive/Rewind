//go:build integration

package integration

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/creative"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

// Isolated fixture database with no workers. Only a synthetic still crosses
// the media boundary. Neither a model nor an external provider is contacted.
func TestCreativeVisualGeneration(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	uid := insertCreatorTestUser(t, dbc)
	s := creative.Service{DB: dbc, UserID: uid, TenantID: db.OSSTenant(), Actor: stitch.Actor{Kind: "user", ID: uid.String()}}
	t.Setenv("EXPORTS_DIR", t.TempDir())
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	blob, err := s.SaveBlob(ctx, img.Bytes(), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Apply(ctx, "", creative.Change{Name: "Generation test", OperationKey: "setup", Put: []creative.Item{
		{ID: "shot", Name: "Opening", Kind: "shot", Status: "approved", Data: map[string]any{"duration_us": 2000000, "prompt": "Empty stage"}},
		{ID: "output", Name: "Synthetic image", Kind: "media", Data: map[string]any{"blob": blob, "mime": "image/png"}},
		{ID: "budget", Name: "Credits", Kind: "generation_budget", Data: map[string]any{"credits": 7, "limit": 7, "max_active": 5}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	read := func() creative.Project {
		t.Helper()
		result, e := s.Read(ctx, p.ID, 0)
		if e != nil {
			t.Fatal(e)
		}
		return result
	}
	job := func(id, provider string, cost, seed int) creative.Item {
		t.Helper()
		r, e := s.Run(ctx, p.ID, "visual_compile", map[string]any{"shot_id": "shot", "provider": provider, "seed": seed}, false)
		if e != nil {
			t.Fatal(e)
		}
		data := r.Value.(map[string]any)
		data["cost"] = cost
		return creative.Item{ID: id, Name: id, Kind: "generation", Status: "approved", Refs: []string{"shot"}, Data: data}
	}
	args := func(id string) map[string]any { return map[string]any{"id": id, "expected_revision": p.Revision} }
	run := func(action string, a map[string]any) creative.Result {
		t.Helper()
		r, e := s.Run(ctx, p.ID, action, a, true)
		if e != nil {
			t.Fatalf("%s: %v", action, e)
		}
		p = read()
		return r
	}
	countJobs := func(want int) {
		t.Helper()
		var n int
		if e := dbc.Pool.QueryRow(ctx, "SELECT count(*) FROM ml_jobs WHERE kind='image_gen'").Scan(&n); e != nil || n != want {
			t.Fatalf("got %d jobs, want %d: %v", n, want, e)
		}
	}
	p, err = s.Apply(ctx, p.ID, creative.Change{ExpectedRevision: p.Revision, OperationKey: "queue", Put: []creative.Item{
		job("local", "background", 1, 1), job("over-budget", "background", 8, 2), job("manual", "image", 5, 3), job("alternate", "image", 1, 4),
	}})
	if err != nil {
		t.Fatal(err)
	}
	preDispatch := p.Revision
	if _, err = s.Run(ctx, p.ID, "visual_dispatch", args("over-budget"), true); err == nil || !strings.Contains(err.Error(), "credits") {
		t.Fatalf("budget failure: %v", err)
	}
	countJobs(0)
	if read().Revision != preDispatch {
		t.Fatal("rejected enqueue committed a revision")
	}
	first := args("local")
	if _, err = s.Run(ctx, p.ID, "visual_dispatch", first, false); err == nil {
		t.Fatal("read-only enqueue")
	}
	run("visual_dispatch", first)
	local := p.Items["local"].Data
	if local["state"] != "submitted" || local["provider_status"] != "queued" || p.Revision != preDispatch+1 {
		t.Fatalf("local dispatch %#v", local)
	}
	var jobID pgtype.UUID
	if err = jobID.Scan(local["job_id"]); err != nil {
		t.Fatal(err)
	}
	row, err := dbc.Queries(ctx).GetMLJob(ctx, jobID)
	if err != nil || row.Kind != "image_gen" || !bytes.Contains(row.Checkpoint, []byte(uid.String())) {
		t.Fatalf("local job checkpoint: %v", err)
	}
	if _, err = s.Run(ctx, p.ID, "visual_dispatch", first, true); err == nil {
		t.Fatal("stale replay accepted")
	}
	if _, err = s.Run(ctx, p.ID, "visual_dispatch", args("local"), true); err == nil {
		t.Fatal("duplicate submission accepted")
	}
	run("visual_poll", args("local"))
	countJobs(1)
	if _, err = s.Apply(ctx, p.ID, creative.Change{ExpectedRevision: p.Revision, OperationKey: "rewind", Restore: preDispatch}); err == nil {
		t.Fatal("restore reset the ledger")
	}

	run("visual_dispatch", args("manual"))
	if p.Items["manual"].Data["state"] != "uncertain" {
		t.Fatal("manual dispatch needs reconciliation")
	}
	if _, err = s.Run(ctx, p.ID, "visual_dispatch", args("manual"), true); err == nil {
		t.Fatal("uncertain job redispatched")
	}
	receipt := args("manual")
	receipt["state"], receipt["job_id"] = "submitted", "fixture-receipt"
	run("visual_reconcile", receipt)
	if _, err = s.Run(ctx, p.ID, "visual_reconcile", receipt, true); !errors.Is(err, creative.ErrConflict) {
		t.Fatalf("replayed receipt: %v", err)
	}
	complete := args("manual")
	complete["state"], complete["media_id"] = "complete", "output"
	previous := p.Revision
	run("visual_reconcile", complete)
	manual := p.Items["manual"]
	if p.Revision != previous+1 || manual.Data["job_id"] != "fixture-receipt" || manual.Data["state"] != "complete" || manual.Data["output_id"] != "output" || !slices.Contains(manual.Refs, "output") {
		t.Fatalf("import %#v", manual)
	}
	takes := 0
	for _, i := range p.Items {
		if i.Kind != "take" {
			continue
		}
		takes++
		if i.Status != "draft" || i.Data["generation_id"] != "manual" || i.Data["shot_id"] != "shot" || i.Data["media_id"] != "output" || !slices.Contains(i.Refs, "manual") {
			t.Fatalf("missing take provenance %#v", i)
		}
	}
	if takes != 1 {
		t.Fatalf("got %d imported takes", takes)
	}
	complete["expected_revision"] = p.Revision
	if _, err = s.Run(ctx, p.ID, "visual_reconcile", complete, true); err == nil {
		t.Fatal("import replay accepted")
	}
	run("visual_dispatch", args("alternate"))
	receipt["id"], receipt["expected_revision"] = "alternate", p.Revision
	if _, err = s.Run(ctx, p.ID, "visual_reconcile", receipt, true); err == nil || !strings.Contains(err.Error(), "another request") {
		t.Fatalf("duplicate receipt: %v", err)
	}
	if read().Revision != p.Revision {
		t.Fatal("duplicate receipt committed a revision")
	}
	countJobs(1)
}
