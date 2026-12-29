package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/stitch"
	"thirdcoast.systems/rewind/pkg/censor"
)

func TestReexportWithCensorPriority(t *testing.T) {
	got, err := censorReexportPriority(0)
	if err != nil || got != 500 {
		t.Fatalf("default %d %v", got, err)
	}
	got, err = censorReexportPriority(40)
	if err != nil || got != 40 {
		t.Fatalf("caller priority changed to %d %v", got, err)
	}
	got, err = censorReexportPriority(50)
	if err != nil || got != 50 {
		t.Fatalf("explicit 50 changed to %d %v", got, err)
	}
	got, err = censorReexportPriority(900)
	if err != nil || got != 900 {
		t.Fatalf("bottom %d %v", got, err)
	}
	if _, err = censorReexportPriority(1001); err == nil {
		t.Fatal("accepted 1001")
	}
	if _, err = censorReexportPriority(-1); err == nil {
		t.Fatal("accepted negative")
	}
}

func TestReexportWithCensorDryRunWritesNothing(t *testing.T) {
	ctx := censorReexportCtx(t)
	fake := &fakeCensorExport{rev: 4, base: stitch.RenderOptions{Format: "webm", Quality: "max", CaptionMode: "burn", Scope: "range", StartUS: 5, WordHighlight: true}}
	id := "11111111-1111-4111-8111-111111111111"
	batch, err := reexportWithCensor(ctx, fake, []string{id}, 0, true)
	if err != nil || len(batch.IDs) != 0 || len(batch.Items) != 1 || batch.Items[0].Error != "" {
		t.Fatalf("batch=%#v err=%v", batch, err)
	}
	if fake.queued != 0 || fake.priorities != nil || fake.enabled {
		t.Fatalf("dry run wrote %#v", fake)
	}
	if _, err = reexportWithCensor(ctx, fake, nil, 0, true); err == nil || !strings.Contains(err.Error(), "project_ids") {
		t.Fatalf("empty ids err=%v", err)
	}
	if _, err = ReexportWithCensor(context.Background(), nil, []string{id}, 0, true); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("auth err=%v", err)
	}
}

func TestReexportWithCensorStoresPriority(t *testing.T) {
	ctx := censorReexportCtx(t)
	id := "22222222-2222-4222-8222-222222222222"
	jobID := pgtype.UUID{Bytes: uuid.MustParse("33333333-3333-4333-8333-333333333333"), Valid: true}
	none := &fakeCensorExport{rev: 9, base: stitch.RenderOptions{Format: "webm", Quality: "max", CaptionMode: "srt", Scope: "range", StartUS: 8}, jobID: jobID}
	batch, err := reexportWithCensor(ctx, none, []string{id}, 0, false)
	if err != nil || len(batch.IDs) != 1 || batch.IDs[0] != uuidString(jobID) {
		t.Fatalf("batch=%#v err=%v", batch, err)
	}
	if !none.enabled || none.queued != 1 || len(none.priorities) != 1 || none.priorities[0] != 500 {
		t.Fatalf("default priority %#v", none)
	}
	explicit := &fakeCensorExport{rev: 9, base: stitch.RenderOptions{Format: "mp4"}, jobID: jobID}
	if _, err = reexportWithCensor(ctx, explicit, []string{id}, 50, false); err != nil || len(explicit.priorities) != 1 || explicit.priorities[0] != 50 {
		t.Fatalf("explicit priority %#v err=%v", explicit, err)
	}
	body, err := censorReexportResult(0, true, nil, []string{id}, nil)
	if err != nil || body["priority"] != 500 {
		t.Fatalf("result default %#v %v", body, err)
	}
	body, err = censorReexportResult(50, false, []string{uuidString(jobID)}, nil, nil)
	if err != nil || body["priority"] != 50 {
		t.Fatalf("result 50 %#v %v", body, err)
	}
	opts := none.opts[0]
	if opts.Format != "webm" || opts.Quality != "max" || opts.CaptionMode != "srt" || opts.Scope != "all" || opts.StartUS != 0 {
		t.Fatalf("options %#v", opts)
	}
	if opts.Censor == nil || !opts.Censor.Enabled || opts.Censor.Mode != "tone" || opts.Censor.Mask != "bleep" {
		t.Fatalf("censor %#v", opts.Censor)
	}
	readCtx := withToken(context.Background(), &db.APIToken{
		UserID: pgtype.UUID{Bytes: uuid.MustParse("44444444-4444-4444-4444-444444444444"), Valid: true},
		Scopes: []string{"mcp:read"},
	})
	if _, err = reexportWithCensor(readCtx, none, []string{id}, 0, false); err == nil || !strings.Contains(err.Error(), "mcp:write") {
		t.Fatalf("write err=%v", err)
	}
}

func TestReexportWithCensorForUserSkipsMCPToken(t *testing.T) {
	owner := pgtype.UUID{Bytes: uuid.MustParse("55555555-5555-4555-8555-555555555555"), Valid: true}
	if _, err := ReexportWithCensorForUser(context.Background(), nil, pgtype.UUID{}, []string{"11111111-1111-4111-8111-111111111111"}, 0, true); err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("missing owner err=%v", err)
	}
	fake := &fakeCensorExport{rev: 2, base: stitch.RenderOptions{Format: "mp4"}}
	batch, err := reexportOwned(context.Background(), fake, owner, []string{"11111111-1111-4111-8111-111111111111"}, 500, true)
	if err != nil || len(batch.IDs) != 0 || fake.queued != 0 {
		t.Fatalf("session dry run batch=%#v err=%v fake=%#v", batch, err, fake)
	}
}

func TestApplyCensorReexportOptionsTurnsCensorOn(t *testing.T) {
	opt := censor.Options{Enabled: false, Mode: "silence", Mask: "asterisks"}
	got := applyCensorReexportOptions(stitch.RenderOptions{CaptionMode: "none", WordHighlight: true}, opt)
	if got.Scope != "all" || got.WordHighlight || got.Censor == nil || !got.Censor.Enabled || got.Censor.Mode != "silence" {
		t.Fatalf("%#v", got)
	}
}

type fakeCensorExport struct {
	rev        int64
	base       stitch.RenderOptions
	jobID      pgtype.UUID
	enabled    bool
	queued     int
	fresh      int
	priorities []int
	opts       []stitch.RenderOptions
	err        error
	fail       map[string]error
}

func (f *fakeCensorExport) Prepare(_ context.Context, _, project pgtype.UUID, write bool) (int64, stitch.RenderOptions, error) {
	if f.err != nil {
		return 0, stitch.RenderOptions{}, f.err
	}
	if err, ok := f.fail[uuidString(project)]; ok {
		return 0, stitch.RenderOptions{}, err
	}
	if write {
		f.enabled = true
	}
	return f.rev, f.base, nil
}

func (f *fakeCensorExport) QueueExportFresh(_ context.Context, _, _ pgtype.UUID, _ int64, key string, opts stitch.RenderOptions, priority int) (stitch.RenderJob, error) {
	if strings.TrimSpace(key) == "" {
		return stitch.RenderJob{}, errors.New("missing key")
	}
	f.queued++
	f.fresh++
	f.opts = append(f.opts, opts)
	f.priorities = append(f.priorities, priority)
	return stitch.RenderJob{ID: f.jobID, Status: "queued"}, nil
}

func TestReexportPartialFailureReturnsReceipts(t *testing.T) {
	ctx := censorReexportCtx(t)
	good := "11111111-1111-4111-8111-111111111111"
	bad := "22222222-2222-4222-8222-222222222222"
	jobID := pgtype.UUID{Bytes: uuid.MustParse("33333333-3333-4333-8333-333333333333"), Valid: true}
	fake := &fakeCensorExport{
		rev:   3,
		base:  stitch.RenderOptions{Format: "mp4"},
		jobID: jobID,
		fail:  map[string]error{bad: errors.New("video unavailable")},
	}
	batch, err := reexportWithCensor(ctx, fake, []string{good, bad, "not-a-uuid"}, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.IDs) != 1 || batch.IDs[0] != uuidString(jobID) || fake.queued != 1 {
		t.Fatalf("queued %#v calls=%d", batch, fake.queued)
	}
	if len(batch.Items) != 3 || batch.Items[0].ExportID != uuidString(jobID) || batch.Items[0].Error != "" {
		t.Fatalf("good %#v", batch.Items)
	}
	if batch.Items[1].ProjectID != bad || batch.Items[1].ExportID != "" || !strings.Contains(batch.Items[1].Error, "unavailable") {
		t.Fatalf("bad %#v", batch.Items[1])
	}
	if batch.Items[2].Error != "not found" {
		t.Fatalf("parse %#v", batch.Items[2])
	}
	body, err := censorReexportResult(0, false, batch.IDs, nil, batch.Items)
	if err != nil {
		t.Fatal(err)
	}
	rows, ok := body["results"].([]CensorReexportItem)
	if !ok || len(rows) != 3 || body["queued_ids"] == nil {
		t.Fatalf("body %#v", body)
	}
}

func TestReexportWithCensorRequestsFreshExport(t *testing.T) {
	ctx := censorReexportCtx(t)
	fake := &fakeCensorExport{rev: 12, base: stitch.RenderOptions{Format: "mp4"}}
	_, err := reexportWithCensor(ctx, fake, []string{"11111111-1111-4111-8111-111111111111"}, 0, false)
	if err != nil || fake.queued != 1 || fake.fresh != 1 {
		t.Fatalf("re-export did not use the fresh queue: calls=%d fresh=%d err=%v", fake.queued, fake.fresh, err)
	}
}

func censorReexportCtx(t *testing.T) context.Context {
	t.Helper()
	snap := runtimecfg.Defaults()
	snap["censor.enabled"] = true
	snap["censor.mode"] = "tone"
	snap["censor.mask"] = "bleep"
	ctx := runtimecfg.WithSnapshot(context.Background(), snap)
	return withToken(ctx, &db.APIToken{
		UserID: pgtype.UUID{Bytes: uuid.MustParse("44444444-4444-4444-4444-444444444444"), Valid: true},
		Scopes: []string{"mcp:write"},
	})
}
