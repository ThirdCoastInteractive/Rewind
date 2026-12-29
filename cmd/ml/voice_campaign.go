package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/voicecampaign"
	"thirdcoast.systems/rewind/internal/voicematch"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// Only this explicitly authorized chain gets these local model choices. The live
// global pause and every broad producer retain their existing settings.
func voiceCampaignContext(ctx context.Context) context.Context {
	values := runtimecfg.Current()
	for key := range values {
		values[key] = runtimecfg.Value(ctx, key)
	}
	values["diarize.model"] = diarize.ModelNemotron3
	values["audio_events.model"] = audioevents.ModelYAMNet
	return voicecampaign.WithScope(runtimecfg.WithSnapshot(ctx, values))
}

func runVoiceCampaigns(ctx context.Context, dbc *db.DatabaseConnection, downloads string, ollama *mlcore.Ollama) {
	service := voicecampaign.New(dbc)
	refreshed := time.Time{}
	for ctx.Err() == nil {
		if time.Since(refreshed) >= 30*time.Second {
			if err := service.Refresh(ctx); err != nil {
				slog.Warn("refresh voice scopes", "error", err)
			}
			refreshed = time.Now()
		}
		task, err := service.Next(ctx)
		if err == nil {
			runVoiceCampaignTask(ctx, dbc, service, task, downloads, ollama)
		} else if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("claim voice scope", "error", err)
		}
		if !sleepCtx(ctx, 5*time.Second) {
			return
		}
	}
}

func runVoiceCampaignTask(root context.Context, dbc *db.DatabaseConnection, service *voicecampaign.Service, task voicecampaign.Task, downloads string, ollama *mlcore.Ollama) {
	ctx, cancel := context.WithCancel(voiceCampaignContext(root))
	defer cancel()
	if task.TenantScoped {
		ctx = plugin.WithTenantScope(ctx, task.TenantID, true)
	}
	if guards := plugin.Guards(); guards != nil {
		actor := &plugin.Actor{UserID: uuidString(task.ActorID), Roles: []string{task.ActorRole}}
		if task.TenantScoped {
			actor.TenantID = task.TenantID
		}
		if !guards.Allow(ctx, actor, plugin.ActionVideoWrite, uuidString(task.VideoID)) {
			cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer done()
			_ = service.Finish(cleanup, task, "failed", "Access to this video is no longer allowed", 0, false)
			return
		}
	}
	// Heartbeat errors do not revoke valid ownership. Only a confirmed stopped scope
	// cancels work; processMLJob separately maintains the actual inference lease.
	go func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				check, done := context.WithTimeout(ctx, 3*time.Second)
				active, err := service.Heartbeat(check, task)
				done()
				if err == nil && !active {
					cancel()
					return
				}
			}
		}
	}()
	state, note, retry, attempted := "pending", "", 15*time.Second, false
	defer func() {
		cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer done()
		if err := service.Finish(cleanup, task, state, note, retry, attempted); err != nil && !errors.Is(err, voicecampaign.ErrCancelled) {
			slog.Warn("finish voice scope", "error", err)
		}
	}()
	if task.Attempts >= 12 {
		state, note = "failed", "Voice scope reached its bounded retry limit; start a new explicit scan to retry."
		return
	}
	// General Jobs Cancel/Pause controls also apply to a campaign stage. Never
	// recreate a cancelled stage simply because its prerequisite is still missing.
	if task.PreviousJobID.Valid {
		previous, err := dbc.Queries(ctx).GetMLJob(ctx, task.PreviousJobID)
		if err != nil {
			note = err.Error()
			return
		}
		if previous.Status == "cancelled" {
			state, note = "cancelled", "Stage cancelled in Jobs"
			return
		}
		if previous.Status == "paused" && previous.LastError != "voice campaign paused" {
			note = "Stage paused in Jobs"
			return
		}
		if previous.Status == "failed" {
			state, note = "failed", previous.LastError
			return
		}
	}
	spec, complete, err := planVoiceCampaign(ctx, dbc, task.VideoID, downloads)
	if err != nil {
		note = err.Error()
		return
	}
	if complete {
		state = "completed"
		retry = 0
		return
	}
	// Prepare only the necessary local runtime before taking a job attempt. The
	// process lifetime is the ML lifetime, not a short scope request's lifetime.
	readyCtx, done := context.WithTimeout(ctx, 32*time.Minute)
	err = prepareVoiceCampaignRuntime(readyCtx, root, spec.Kind)
	done()
	if err != nil {
		note = err.Error()
		retry = time.Minute
		return
	}
	spec.ModelAlias = spec.Model
	switch spec.Kind {
	case "audio_events":
		spec.Model = audioEventsDigest(ctx)
	case "diarize":
		spec.Model = diarizeDigest(ctx)
	}
	jobID, err := service.Assign(ctx, task, spec)
	if err != nil {
		if errors.Is(err, voicecampaign.ErrCancelled) {
			state = "cancelled"
		}
		note = err.Error()
		return
	}
	job, err := dbc.Queries(ctx).ClaimVoiceCampaignMLJob(ctx, &db.ClaimVoiceCampaignMLJobParams{JobID: jobID, TargetID: task.ID, TargetLease: task.Lease, WorkerID: "voice-campaign-" + uuidString(task.ID), MaxAttempts: int32(maxMLAttempts(ctx))})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if exhausted, readErr := dbc.Queries(ctx).GetMLJob(ctx, jobID); readErr == nil && exhausted.Status == "failed" {
				state, note = "failed", exhausted.LastError
			} else if readErr != nil && !errors.Is(readErr, pgx.ErrNoRows) {
				note = readErr.Error()
			}
		} else {
			note = err.Error()
		}
		return
	}
	attempted = true
	err = processMLJob(ctx, dbc, job, downloads, ollama)
	if err != nil {
		note = err.Error()
	}
	// State from the durable row wins over a possibly-cancelled request outcome.
	cleanup, release := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer release()
	final, ferr := dbc.Queries(cleanup).GetMLJob(cleanup, jobID)
	if ferr != nil {
		note = ferr.Error()
		return
	}
	switch final.Status {
	case "cancelled":
		state, note = "cancelled", "Stage cancelled"
	case "failed":
		state, note = "failed", final.LastError
	case "succeeded":
		note = ""
		retry = 0
		if spec.Kind == "voice_match" {
			// Capture the post-publication gallery, including newly enrolled references.
			hash, _, err := voiceCampaignGallery(cleanup, dbc, task.VideoID)
			if err != nil {
				note = err.Error()
				return
			}
			if _, err = dbc.Exec(cleanup, `UPDATE ml_jobs SET checkpoint=COALESCE(checkpoint,'{}'::jsonb)||jsonb_build_object('voice_campaign_gallery',$2::text) WHERE id=$1 AND status='succeeded' AND lease_token=$3`, jobID, hash, job.LeaseToken); err != nil {
				note = err.Error()
				return
			}
			state = "completed"
		}
	}
}

func planVoiceCampaign(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, downloads string) (voicecampaign.JobSpec, bool, error) {
	q := dbc.Queries(ctx)
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		return voicecampaign.JobSpec{}, false, err
	}
	path, cleanup := resolveVideoPath(ctx, video, downloads)
	if cleanup != nil {
		defer cleanup()
	}
	if path == "" {
		return voicecampaign.JobSpec{}, false, fmt.Errorf("waiting_assets: archived media is not available")
	}
	source, err := audioevents.FingerprintFile(path)
	if err != nil {
		return voicecampaign.JobSpec{}, false, err
	}
	turns, err := q.GetSpeakerTurns(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return voicecampaign.JobSpec{}, false, err
	}
	// Current speaker evidence is enough for voice matching. No captions or context
	// job is a prerequisite, and an existing valid diarization is not redone.
	if err == nil && diarize.SpeakersCurrent(turns.Fingerprint, turns.SourceFingerprint, source, turns.Turns) {
		_, turnHash, err := validatedStoredTurns(turns.Turns)
		if err != nil {
			return voicecampaign.JobSpec{}, false, err
		}
		if turnHash != turns.TurnHash {
			return voicecampaign.JobSpec{}, false, fmt.Errorf("stored speaker evidence has an invalid turn fingerprint")
		}
		eligible, err := voicematch.HasEligibleProfiles(ctx, q, videoID)
		if err != nil {
			return voicecampaign.JobSpec{}, false, err
		}
		if !eligible {
			return voicecampaign.JobSpec{}, false, fmt.Errorf("waiting_model: no enabled voice profile has usable references or pending enrollment")
		}
		input := source + ":" + turnHash
		hash, changed, err := voiceCampaignGallery(ctx, dbc, videoID)
		if err != nil {
			return voicecampaign.JobSpec{}, false, err
		}
		var current bool
		err = func() error {
			v, err := sqlcQueries(dbc).VoiceCampaignPlanVoiceCampaignArgs(ctx, videoID, input, voicematch.PromptVersion, hash, changed)
			if err != nil {
				return err
			}
			if err = sqlcAssign(&current, v); err != nil {
				return err
			}
			return nil
		}()
		return voicecampaign.JobSpec{Kind: "voice_match", InputHash: input, Model: voicematch.Model, Prompt: voicematch.PromptVersion}, current, err
	}
	set, err := q.GetLatestAudioEventSet(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return voicecampaign.JobSpec{}, false, err
	}
	if err != nil || !audioevents.SetCurrent(set.Status, set.SourceFingerprint, set.ConfigHash, source, audioevents.ConfigHash()) {
		return voicecampaign.JobSpec{Kind: "audio_events", InputHash: source, Model: audioevents.ModelYAMNet, Prompt: audioevents.ConfigVersion}, false, nil
	}
	analysis, err := diarize.CurrentAnalysisFingerprint(ctx, q, videoID, source)
	if err != nil {
		return voicecampaign.JobSpec{}, false, err
	}
	return voicecampaign.JobSpec{Kind: "diarize", InputHash: source + ":" + analysis, Model: diarize.ModelNemotron3, Prompt: diarize.PromptVersion}, false, nil
}

// Gallery evidence is small and independent of video duration. Include disabled
// profiles and unready references too, so removals/eligibility changes invalidate
// a previous comparison. No transcript or speaker turn JSON is loaded here.
func voiceCampaignGallery(ctx context.Context, dbc *db.DatabaseConnection, video pgtype.UUID) (string, time.Time, error) {
	var hash string
	var changed time.Time
	err := func() error {
		v, err := sqlcQueries(dbc).VoiceCampaignVoiceCampaignGalleryArgs(ctx, video)
		if err != nil {
			return err
		}
		if v == nil {
			return err
		}
		if err = sqlcAssign(&hash, v.Md5); err != nil {
			return err
		}
		if err = sqlcAssign(&changed, v.Coalesce); err != nil {
			return err
		}
		return nil
	}()
	return hash, changed, err
}

func prepareVoiceCampaignRuntime(ctx, root context.Context, kind string) error {
	switch kind {
	case "audio_events":
		client := audioevents.FromEnv()
		if models, err := client.Models(ctx); err == nil {
			if _, ok := audioevents.Ready(models.Models, audioevents.ModelYAMNet); ok {
				audioEventsRuntimeReady.Store(true)
				return nil
			}
		}
		if localHTTPHost(client.URL) {
			if err := ensureAudioEvents(ctx, envOr("RUNTIME_DIR", defaultRuntimeDir)); err != nil {
				return err
			}
			maybeStartAudioEvents(root)
		}
		_, err := client.EnsureReady(ctx, audioevents.ModelYAMNet)
		if err == nil {
			audioEventsRuntimeReady.Store(true)
		}
		return err
	case "diarize", "voice_match":
		c := diarize.FromEnv()
		if kind == "voice_match" {
			if model, err := c.VoiceModel(ctx); err == nil && model.Ready && model.Fingerprint != "" {
				return nil
			}
		} else {
			if models, err := c.Models(ctx); err == nil {
				if _, ok := diarize.Ready(models.Models, diarize.ModelNemotron3); ok {
					return nil
				}
			}
		}
		if localHTTPHost(c.URL) {
			if err := ensureDiarize(ctx, envOr("RUNTIME_DIR", defaultRuntimeDir), runtimecfg.String(ctx, "diarize.device")); err != nil {
				return err
			}
			maybeStartDiarize(root, runtimecfg.String(ctx, "diarize.device"))
		}
		healthDeadline := time.Now().Add(2 * time.Minute)
		for c.Health(ctx) != nil {
			if !time.Now().Before(healthDeadline) {
				return fmt.Errorf("waiting_model: speaker sidecar is unavailable")
			}
			if !sleepCtx(ctx, 2*time.Second) {
				return ctx.Err()
			}
		}
		if kind == "voice_match" {
			return ensureVoiceSidecar(ctx)
		}
		models, err := c.Models(ctx)
		if err != nil {
			return err
		}
		if _, ok := diarize.Ready(models.Models, diarize.ModelNemotron3); ok {
			return nil
		}
		if err := c.Install(ctx, diarize.ModelNemotron3); err != nil {
			return err
		}
		models, err = c.Models(ctx)
		if err != nil {
			return err
		}
		if _, ok := diarize.Ready(models.Models, diarize.ModelNemotron3); !ok {
			return fmt.Errorf("waiting_model: speaker weights are not ready")
		}
	}
	return nil
}
