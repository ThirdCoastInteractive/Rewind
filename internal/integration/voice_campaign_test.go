//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/voicecampaign"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestVoiceCampaignOwnershipAndDurableControls(t *testing.T) {
	ctx := context.Background()
	dbc, actor, _ := stitchRenderDedupeDB(t, ctx)
	service := voicecampaign.New(dbc)
	show, other, tenant := voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO creators(id,name) VALUES($1,'Kino'),($2,'Other')`, show, other)
	channel := voiceMatchInsertChannel(t, ctx, dbc.Pool, show, "Linked exact channel")
	video := voiceMatchInsertVideo(t, ctx, dbc.Pool, actor, tenant, "Explicit")
	fallback := voiceMatchInsertVideo(t, ctx, dbc.Pool, actor, tenant, "Channel fallback")
	excluded := voiceMatchInsertVideo(t, ctx, dbc.Pool, actor, tenant, "Explicit other show overrides channel")
	foreign := voiceMatchInsertVideo(t, ctx, dbc.Pool, actor, voiceMatchUUID(), "Other tenant")
	exec(`UPDATE videos SET video_path='fixture.mp4' WHERE id IN ($1,$2)`, video, foreign)
	exec(`INSERT INTO video_shows(video_id,show_creator_id,source) VALUES($1,$2,'manual'),($3,$2,'manual')`, video, show, foreign)
	exec(`UPDATE videos SET video_path='fixture.mp4',channel_row_id=$2 WHERE id IN ($1,$3)`, fallback, channel, excluded)
	exec(`INSERT INTO video_shows(video_id,show_creator_id,source) VALUES($1,$2,'manual')`, excluded, other)
	scoped := plugin.WithTenantScope(ctx, tenant.String(), true)
	preview, err := service.Preview(scoped, actor, voicecampaign.Request{ShowID: show.String(), MaxVideos: 20})
	if err != nil || preview.Eligible != 2 || preview.Existing != 0 {
		t.Fatalf("preview=%+v %v", preview, err)
	}
	status, err := service.Start(scoped, actor, voicecampaign.Request{ShowID: show.String(), ScanExisting: true, MaxVideos: 1})
	if err != nil || status.Selected != 1 {
		t.Fatalf("start=%+v %v", status, err)
	}
	if _, err = service.Get(ctx, voiceMatchUUID(), status.ID); !errors.Is(err, voicecampaign.ErrNotFound) {
		t.Fatalf("foreign actor read: %v", err)
	}
	task, err := service.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.Next(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("second concurrent target claimed: %v", err)
	}
	spec := voicecampaign.JobSpec{Kind: "audio_events", InputHash: "media", Model: "yamnet", Prompt: "current"}
	jobID, err := service.Assign(ctx, task, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Queries(ctx).ClaimMLJobByID(ctx, &db.ClaimMLJobByIDParams{ID: jobID, WorkerID: "manual"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("manual stole reserved stage: %v", err)
	}
	broad := &db.ClaimMLJobParams{WorkerID: "broad", Kinds: []string{"audio_events"}, SlotLimit: 4, MaxPriority: 200}
	if _, err = dbc.Queries(ctx).ClaimMLJob(ctx, broad); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("broad stole reserved stage: %v", err)
	}
	exec(`INSERT INTO runtime_settings(key,value) VALUES('ml.paused','true') ON CONFLICT(key) DO UPDATE SET value='true'`)
	claimed, err := dbc.Queries(ctx).ClaimVoiceCampaignMLJob(ctx, &db.ClaimVoiceCampaignMLJobParams{JobID: jobID, TargetID: task.ID, TargetLease: task.Lease, WorkerID: "voice-campaign-test"})
	if err != nil || claimed.Attempts != 1 {
		t.Fatalf("explicit scoped claim while paused: %+v %v", claimed, err)
	}
	if _, err = service.SetPaused(scoped, actor, status.ID, true); err != nil {
		t.Fatal(err)
	}
	if active, err := dbc.Queries(ctx).MLJobLeaseActive(ctx, jobID, claimed.LeaseToken); err != nil || active {
		t.Fatalf("pause did not fence claim: %v %v", active, err)
	}
	if _, err = service.Next(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("paused scope refilled: %v", err)
	}
	if _, err = service.SetPaused(scoped, actor, status.ID, false); err != nil {
		t.Fatal(err)
	}
	task, err = service.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.Assign(ctx, task, spec); err != nil {
		t.Fatalf("scope resume: %v", err)
	}
	wrongModel := spec
	wrongModel.Model = "other-weights"
	if _, err = service.Assign(ctx, task, wrongModel); !errors.Is(err, voicecampaign.ErrBusy) {
		t.Fatalf("wrong model reused reserved stage: %v", err)
	}
	// General Jobs Pause remains paused even when the scope itself is active.
	exec(`UPDATE ml_jobs SET status='paused',last_error='pause requested' WHERE id=$1`, jobID)
	if _, err = service.Assign(ctx, task, spec); !errors.Is(err, voicecampaign.ErrBusy) {
		t.Fatalf("general Jobs pause bypassed: %v", err)
	}
	exec(`UPDATE ml_jobs SET status='queued',last_error='' WHERE id=$1`, jobID)
	if _, err = dbc.Queries(ctx).CancelMLJob(ctx, jobID); err != nil {
		t.Fatal(err)
	}
	if _, err = service.Assign(ctx, task, spec); !errors.Is(err, voicecampaign.ErrCancelled) {
		t.Fatalf("general Jobs cancellation resurrected: %v", err)
	}
	if _, err = service.Cancel(scoped, actor, status.ID); err != nil {
		t.Fatal(err)
	}
	if err = service.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = service.Next(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("cancelled snapshot refilled: %v", err)
	}
	// Adopting an unclaimed idle row does not authorize cancelling its original work.
	status, err = service.Start(scoped, actor, voicecampaign.Request{ShowID: show.String(), ScanExisting: true, MaxVideos: 1})
	if err != nil {
		t.Fatal(err)
	}
	task, err = service.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	manual := voiceMatchUUID()
	exec(`INSERT INTO ml_jobs(id,video_id,kind,status,input_hash,model_digest,prompt_version) VALUES($1,$2,'diarize','queued','new-media','nemotron-3','v1')`, manual, task.VideoID)
	adopted, err := service.Assign(ctx, task, voicecampaign.JobSpec{Kind: "diarize", InputHash: "new-media", Model: "nemotron-3", Prompt: "v1"})
	if err != nil || adopted != manual {
		t.Fatalf("adopt=%v %v", adopted, err)
	}
	if _, err = service.Cancel(scoped, actor, status.ID); err != nil {
		t.Fatal(err)
	}
	row, err := dbc.Queries(ctx).GetMLJob(ctx, manual)
	if err != nil || row.Status != "queued" || row.VoiceCampaignTargetID.Valid {
		t.Fatalf("unclaimed manual work changed: %+v %v", row, err)
	}
	// A terminal target cancels only the open row it created, before releasing it.
	status, err = service.Start(scoped, actor, voicecampaign.Request{ShowID: show.String(), ScanExisting: true, MaxVideos: 1})
	if err != nil {
		t.Fatal(err)
	}
	task, err = service.Next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	own, err := service.Assign(ctx, task, voicecampaign.JobSpec{Kind: "voice_match", InputHash: "input", Model: "resemblyzer", Prompt: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE ml_jobs SET status='retry_wait' WHERE id=$1`, own)
	if err = service.Finish(ctx, task, "failed", "bounded attempts", 0, true); err != nil {
		t.Fatal(err)
	}
	row, err = dbc.Queries(ctx).GetMLJob(ctx, own)
	if err != nil || row.Status != "cancelled" || row.VoiceCampaignTargetID.Valid {
		t.Fatalf("terminal target stranded queued work: %+v %v", row, err)
	}
	if err = service.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	status, err = service.Get(scoped, actor, status.ID)
	if err != nil || status.State != "completed" || status.Failed != 1 {
		t.Fatalf("bounded snapshot state: %+v %v", status, err)
	}
	var paused bool
	if err = dbc.QueryRow(ctx, `SELECT value='true'::jsonb FROM runtime_settings WHERE key='ml.paused'`).Scan(&paused); err != nil || !paused {
		t.Fatalf("global pause changed: %v %v", paused, err)
	}
}

func TestVoiceCampaignNewCutoffBoundAndNoRefill(t *testing.T) {
	ctx := context.Background()
	dbc, actor, _ := stitchRenderDedupeDB(t, ctx)
	service := voicecampaign.New(dbc)
	show, tenant := voiceMatchUUID(), voiceMatchUUID()
	if _, err := dbc.Exec(ctx, `INSERT INTO creators(id,name) VALUES($1,'Kino')`, show); err != nil {
		t.Fatal(err)
	}
	old := voiceMatchInsertVideo(t, ctx, dbc.Pool, actor, tenant, "Old")
	if _, err := dbc.Exec(ctx, `UPDATE videos SET video_path='old.mp4',created_at=now()-interval '1 day' WHERE id=$1`, old); err != nil {
		t.Fatal(err)
	}
	if _, err := dbc.Exec(ctx, `INSERT INTO video_shows(video_id,show_creator_id,source) VALUES($1,$2,'manual')`, old, show); err != nil {
		t.Fatal(err)
	}
	status, err := service.Start(ctx, actor, voicecampaign.Request{ShowID: show.String(), AutoNew: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = service.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	status, err = service.Get(ctx, actor, status.ID)
	if err != nil || status.Selected != 0 {
		t.Fatalf("auto-only backfilled history: %+v %v", status, err)
	}
	channel := voiceMatchInsertChannel(t, ctx, dbc.Pool, show, "Exact linked channel")
	for i := 0; i < 25; i++ {
		v := voiceMatchInsertVideo(t, ctx, dbc.Pool, actor, tenant, "New")
		if _, err := dbc.Exec(ctx, `UPDATE videos SET channel_row_id=$2,video_path='new.mp4' WHERE id=$1`, v, channel); err != nil {
			t.Fatal(err)
		}
	}
	if err = service.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	status, err = service.Get(ctx, actor, status.ID)
	if err != nil || status.Selected != 20 {
		t.Fatalf("unbounded open backlog: %+v %v", status, err)
	}
	if _, err = service.Cancel(ctx, actor, status.ID); err != nil {
		t.Fatal(err)
	}
	if err = service.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	status, err = service.Get(ctx, actor, status.ID)
	if err != nil || status.Selected != 20 || status.Cancelled != 20 || status.AutoNew {
		t.Fatalf("cancelled rule refilled: %+v %v", status, err)
	}
	// New disabled owners cannot claim a persisted target.
	status, err = service.Start(ctx, actor, voicecampaign.Request{ShowID: show.String(), ScanExisting: true, MaxVideos: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dbc.Exec(ctx, `UPDATE users SET enabled=false WHERE id=$1`, actor); err != nil {
		t.Fatal(err)
	}
	if _, err = service.Next(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("disabled owner claimed: %v", err)
	}
}

func TestVoiceCampaignAdministratorControlsStayInTenant(t *testing.T) {
	ctx := context.Background()
	dbc, owner, _ := stitchRenderDedupeDB(t, ctx)
	service := voicecampaign.New(dbc)
	admin, ordinary, disabled, deleted := voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID(), voiceMatchUUID()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := dbc.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, actor := range []pgtype.UUID{admin, ordinary, disabled, deleted} {
		exec(`INSERT INTO users(id,user_name,email,password,enabled,role) VALUES($1,$2,$2,'fixture',true,'admin')`, actor, actor.String())
	}
	exec(`UPDATE users SET role='user' WHERE id=$1`, ordinary)
	exec(`UPDATE users SET enabled=false WHERE id=$1`, disabled)
	exec(`UPDATE users SET deleted_at=now() WHERE id=$1`, deleted)
	tenantA, tenantB := voiceMatchUUID(), voiceMatchUUID()
	ctxA := plugin.WithTenantScope(ctx, tenantA.String(), true)
	ctxB := plugin.WithTenantScope(ctx, tenantB.String(), true)
	start := func(scope context.Context) voicecampaign.Status {
		t.Helper()
		show := voiceMatchUUID()
		exec(`INSERT INTO creators(id,name) VALUES($1,'Exact associated show')`, show)
		campaign, err := service.Start(scope, owner, voicecampaign.Request{ShowID: show.String(), AutoNew: true})
		if err != nil {
			t.Fatal(err)
		}
		return campaign
	}
	local, a, b := start(ctx), start(ctxA), start(ctxB)
	requireAbsent := func(scope context.Context, actor pgtype.UUID, campaign string) {
		t.Helper()
		if _, err := service.Get(scope, actor, campaign); !errors.Is(err, voicecampaign.ErrNotFound) {
			t.Fatalf("unauthorized Get: %v", err)
		}
		if _, err := service.SetPaused(scope, actor, campaign, true); !errors.Is(err, voicecampaign.ErrNotFound) {
			t.Fatalf("unauthorized Pause: %v", err)
		}
		if _, err := service.SetPaused(scope, actor, campaign, false); !errors.Is(err, voicecampaign.ErrNotFound) {
			t.Fatalf("unauthorized Resume: %v", err)
		}
		if _, err := service.Cancel(scope, actor, campaign); !errors.Is(err, voicecampaign.ErrNotFound) {
			t.Fatalf("unauthorized Stop: %v", err)
		}
	}
	for _, actor := range []pgtype.UUID{ordinary, disabled, deleted} {
		requireAbsent(ctxA, actor, a.ID)
		rows, err := service.List(ctxA, actor, "")
		if err != nil || len(rows) != 0 {
			t.Fatalf("unauthorized List=%+v %v", rows, err)
		}
	}
	requireAbsent(ctxA, admin, b.ID)
	requireAbsent(ctxB, admin, a.ID)
	requireAbsent(ctx, admin, a.ID)
	requireAbsent(ctxA, admin, local.ID)
	for _, fixture := range []struct {
		ctx context.Context
		id  string
	}{{ctx, local.ID}, {ctxA, a.ID}, {ctxB, b.ID}} {
		rows, err := service.List(fixture.ctx, admin, "")
		if err != nil || len(rows) != 1 || rows[0].ID != fixture.id {
			t.Fatalf("admin tenant List=%+v %v", rows, err)
		}
		if _, err = service.Get(fixture.ctx, admin, fixture.id); err != nil {
			t.Fatalf("admin Get=%v", err)
		}
	}
	paused, err := service.SetPaused(ctxA, admin, a.ID, true)
	if err != nil || !paused.Paused {
		t.Fatalf("admin Pause=%+v %v", paused, err)
	}
	resumed, err := service.SetPaused(ctxA, admin, a.ID, false)
	if err != nil || resumed.Paused || resumed.State != "active" {
		t.Fatalf("admin Resume=%+v %v", resumed, err)
	}
	stopped, err := service.Cancel(ctxA, admin, a.ID)
	if err != nil || stopped.State != "cancelled" || stopped.AutoNew {
		t.Fatalf("admin Stop=%+v %v", stopped, err)
	}
	var actualOwner pgtype.UUID
	if err = dbc.QueryRow(ctx, `SELECT user_id FROM voice_campaigns WHERE id=$1`, a.ID).Scan(&actualOwner); err != nil || actualOwner != owner {
		t.Fatalf("ownership transferred: %v %v", actualOwner, err)
	}
	untouched, err := service.Get(ctxB, owner, b.ID)
	if err != nil || untouched.State != "active" || !untouched.AutoNew {
		t.Fatalf("other tenant changed: %+v %v", untouched, err)
	}
	exec(`UPDATE users SET enabled=false WHERE id=$1`, owner)
	requireAbsent(ctxB, owner, b.ID)
}
