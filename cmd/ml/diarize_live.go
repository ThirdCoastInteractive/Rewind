package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

// The last caption can land just before a restart or a replay handoff.
// Repair missed follow-ons even when no further caption will arrive and
// optional archive catch-up is off. Active and paused lanes stay untouched.
func recoverLiveAnalysis(ctx context.Context, dbc *db.DatabaseConnection) error {
	if runtimecfg.Bool(ctx, "ml.paused") {
		return nil
	}
	rows, err := dbc.Queries(ctx).ListIdleLiveAnalysis(ctx, diarize.LiveSeconds)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.NeedSpeakers {
			if err := maybeEnqueueDiarize(ctx, dbc, row.ID); err != nil {
				slog.Warn("recover live speakers", "video_id", uuidString(row.ID), "error", err)
			}
		}
		if row.NeedContext {
			if err := contextwindow.EnqueuePrefix(ctx, dbc, row.ID); err != nil {
				slog.Warn("recover live context", "video_id", uuidString(row.ID), "error", err)
			}
		}
	}
	return nil
}

// Only one audio claim can be active per video. Queue the next gap after
// finishing this lease and releasing GPU admission. When an archive replaces
// the preview during a claim, its first full job may have hit that same
// uniqueness constraint. Recheck it here as well.
func resumeLiveDiarize(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, finished error) {
	if job.PromptVersion != diarize.LivePrompt && finished == nil {
		return
	}
	if ctx.Err() != nil || runtimecfg.Bool(ctx, "ml.paused") {
		return
	}
	v, err := dbc.Queries(ctx).GetVideoByID(ctx, job.VideoID)
	if err != nil {
		slog.Warn("resume live speakers", "error", err)
		return
	}
	if !v.IngestOpen && job.PromptVersion != diarize.LivePrompt {
		return
	}
	if err := maybeEnqueueDiarize(ctx, dbc, job.VideoID); err != nil {
		slog.Warn("queue next live speakers", "video_id", uuidString(job.VideoID), "error", err)
	}
	if v.IngestOpen && finished == nil {
		if err := contextwindow.EnqueuePrefix(ctx, dbc, job.VideoID); err != nil {
			slog.Warn("queue live context after speakers", "video_id", uuidString(job.VideoID), "error", err)
		}
	}
}

func liveSpeakerBounds(v *db.Video, input string) (start, end float64, ok bool) {
	if !v.IngestOpen || v.PlayableThrough == nil || v.VideoPath == nil {
		return
	}
	source := diarize.LiveFingerprint(*v.VideoPath)
	_, err := fmt.Sscanf(strings.TrimPrefix(input, source+":"), "%f:%f", &start, &end)
	ok = err == nil && source != "" && start >= 0 && math.Mod(start, diarize.LiveSeconds) == 0 &&
		end-start == diarize.LiveSeconds && end <= *v.PlayableThrough && input == diarize.LiveInput(source, start, end)
	return
}

func handleLiveDiarize(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, video *db.Video, path string) (err error) {
	start, end, ok := liveSpeakerBounds(video, job.InputHash)
	if !ok {
		return mlcore.ErrSuperseded
	}
	ctx, done := observability.Start(ctx, "dvr.diarize",
		attribute.String("video.id", uuidString(job.VideoID)), attribute.String("job.id", uuidString(job.ID)),
		attribute.Float64("dvr.start_s", start), attribute.Float64("dvr.end_s", end))
	defer func() { done(err) }()
	q := dbc.Queries(ctx)
	state, err := diarize.LoadLive(ctx, q, job.VideoID)
	if err != nil {
		return err
	}
	source := diarize.LiveFingerprint(*video.VideoPath)
	if state.Source != source {
		state = diarize.LiveState{Source: source}
	}
	for _, r := range state.Coverage {
		if r[0] <= start && r[1] >= end {
			return nil
		}
	}

	return analyzeSpeakerWindow(ctx, dbc, job, path, state, start, end, *video.PlayableThrough)
}

// On long shows, the fixed live label budget may be depleted before a host
// returns. Re-run the archive model in that case. Its timeline keeps an
// expandable set of temporary voices, then ranks labels across the whole show.
func reusableLiveSpeakers(raw []byte) bool {
	var turns []diarize.Turn
	if json.Unmarshal(raw, &turns) != nil || diarize.ValidateTurns(turns) != nil {
		return false
	}
	var speech, pooled float64
	labels := map[string]bool{}
	for _, t := range turns {
		speech += t.End - t.Start
		if t.Pooled {
			pooled += t.End - t.Start
		} else {
			labels[t.Speaker] = true
		}
	}
	return len(labels) < diarize.MaxSpeakers-1 && pooled <= speech*0.1
}

// Fill uncovered intervals from the verified archive. The same lease stays
// active, but each completed interval commits independently for recovery.
// Only the final publication can claim full-file freshness or queue identity.
func finishLiveSpeakers(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, downloadsDir, path string, duration float64, fingerprint, analysisFP string, state diarize.LiveState) error {
	q := dbc.Queries(ctx)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		start, end := archiveSpeakerGap(state.Coverage, duration)
		if end <= start {
			break
		}
		if err := analyzeSpeakerWindow(ctx, dbc, job, path, state, start, end, duration); err != nil {
			return err
		}
		next, err := diarize.LoadLive(ctx, q, job.VideoID)
		if err != nil {
			return err
		}
		if next.Archive != state.Archive || next.Source != state.Source {
			return mlcore.ErrSuperseded
		}
		state = next
	}
	prev, err := q.GetSpeakerTurns(ctx, job.VideoID)
	if err != nil {
		return err
	}
	if prev.SourceFingerprint != state.Source || prev.Fingerprint != fingerprint {
		return mlcore.ErrSuperseded
	}
	var turns []diarize.Turn
	if err = json.Unmarshal(prev.Turns, &turns); err != nil {
		return err
	}
	return publishSpeakerTurns(ctx, dbc, job, downloadsDir, fingerprint, state.Archive, turns, analysisFP)
}

func archiveSpeakerGap(coverage [][2]float64, duration float64) (float64, float64) {
	const maxWindow = 600
	end := duration
	for i := len(coverage) - 1; i >= 0; i-- {
		if coverage[i][1] < end {
			return max(coverage[i][1], end-maxWindow), end
		}
		end = min(end, coverage[i][0])
	}
	return max(0, end-maxWindow), end
}

func analyzeSpeakerWindow(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, path string, state diarize.LiveState, start, end, through float64) (err error) {
	ctx, done := observability.Start(ctx, "dvr.speaker_window", attribute.String("video.id", uuidString(job.VideoID)), attribute.Float64("dvr.start_s", start), attribute.Float64("dvr.end_s", end))
	defer func() { done(err) }()
	q := dbc.Queries(ctx)
	c := diarize.FromEnv()
	device := runtimecfg.String(ctx, "diarize.device")
	if !strings.EqualFold(device, "cpu") {
		if err = admitModel(ctx, "nemotron"); err != nil {
			return err
		}
	}
	offset := max(0.0, start-diarize.LiveOverlap)
	until := min(through, end+diarize.LiveOverlap)
	excluded, _, err := diarize.LoadRegions(ctx, q, job.VideoID, state.Source)
	if err != nil {
		return err
	}
	var skip []diarize.Region
	for _, r := range excluded {
		a, b := max(r.Start, offset), min(r.End, until)
		if a < b {
			skip = append(skip, diarize.Region{Start: a - offset, End: b - offset})
		}
	}
	wav, err := os.CreateTemp("", "live-speakers-*.wav")
	if err != nil {
		return err
	}
	defer os.Remove(wav.Name())
	if err = wav.Close(); err != nil {
		return err
	}
	if err = extractWav16k(ctx, path, wav.Name(), offset, until); err != nil {
		return err
	}
	st, err := os.Stat(wav.Name())
	if err != nil {
		return err
	}
	if st.Size() < int64((end-offset-0.5)*32000) {
		return fmt.Errorf("waiting_assets: partial live speaker audio at %.1fs", start)
	}
	infer, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	turns, model, err := c.DiarizeRegions(infer, wav.Name(), diarize.ModelNemotron3, device, diarize.MaxSpeakers, skip)
	if err != nil {
		return handleDiarizeError(c, err)
	}
	if model == "" {
		return fmt.Errorf("diarize returned no live model fingerprint")
	}
	var voices diarize.VoiceEmbeddingsResponse
	if len(turns) > 0 {
		// Local anonymous continuity only. No identity library is consulted.
		embed, cancelEmbed := context.WithTimeout(ctx, 20*time.Second)
		voices, err = c.VoiceEmbeddings(embed, wav.Name(), "cpu", turns)
		cancelEmbed()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Warn("live voice matching unavailable, using shared audio", "video_id", uuidString(job.VideoID), "error", err)
			voices = diarize.VoiceEmbeddingsResponse{}
		}
	}
	return commitLiveSpeakers(ctx, dbc, job, state, model, turns, voices, offset, start, end)
}

func commitLiveSpeakers(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, state diarize.LiveState, model string, local []diarize.Turn, voices diarize.VoiceEmbeddingsResponse, offset, start, end float64) error {
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
		return leaseLost(err)
	}
	if _, err = q.LockVideoForContext(ctx, job.VideoID); err != nil {
		return err
	}
	v, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		return err
	}
	if job.PromptVersion == diarize.LivePrompt {
		a, b, ok := liveSpeakerBounds(v, job.InputHash)
		if !ok || a != start || b != end {
			return mlcore.ErrSuperseded
		}
	} else {
		if v.IngestOpen || v.VideoPath == nil || v.DurationSeconds == nil || float64(*v.DurationSeconds) < end {
			return mlcore.ErrSuperseded
		}
		current, err := audioevents.FingerprintFile(*v.VideoPath)
		if err != nil || current != state.Archive {
			return mlcore.ErrSuperseded
		}
	}
	prev, err := q.GetSpeakerTurns(ctx, job.VideoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var prior []diarize.Turn
	if job.PromptVersion != diarize.LivePrompt && (prev == nil || prev.SourceFingerprint != state.Source || prev.Fingerprint != model) {
		return mlcore.ErrSuperseded
	}
	if prev != nil && prev.SourceFingerprint == state.Source {
		if err = json.Unmarshal(prev.Turns, &prior); err != nil {
			return err
		}
	}
	turns := state.Merge(prior, local, voices, offset, start, end)
	zones, err := deadzone.Spans(ctx, q, job.VideoID)
	if err != nil {
		return err
	}
	if len(zones) > 0 {
		kept := turns[:0]
		for _, t := range turns {
			a, b, ok := deadzone.ClipSpan(t.Start, t.End, zones)
			if ok {
				t.Start, t.End = a, b
				kept = append(kept, t)
			}
		}
		turns = kept
	}
	raw, err := json.Marshal(turns)
	if err != nil {
		return err
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(raw))
	if err = q.UpsertSpeakerTurns(ctx, &db.UpsertSpeakerTurnsParams{
		VideoID: job.VideoID, Model: diarize.ModelNemotron3, Fingerprint: model,
		Source: "audio", SourceFingerprint: state.Source, Turns: raw, TurnHash: sum, AnalysisFingerprint: diarize.LivePrompt,
	}); err != nil {
		return err
	}
	if prev != nil && prev.SourceFingerprint == state.Source && prev.TurnHash != sum {
		if err = deadzone.RetargetTurnHash(ctx, q, job.VideoID, state.Source, prev.TurnHash, sum, diarizeSpeakerLabels(turns)); err != nil {
			return err
		}
	}
	raw, err = json.Marshal(state)
	if err != nil {
		return err
	}
	if err = q.UpsertLiveSpeakerState(ctx, &db.UpsertLiveSpeakerStateParams{VideoID: job.VideoID, State: raw}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
