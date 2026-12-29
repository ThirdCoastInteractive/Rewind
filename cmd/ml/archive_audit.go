package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/text/language"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/audioevents"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/diarize"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

const (
	auditBatch       = 128
	auditRepairLimit = 4
	auditTrack       = "archive-sidecar-v1:"
	auditGap         = "archive-gap-v1:"
)

// Run from the single maintenance loop. A cursor is only an optimization.
// Durable job identities, not the cursor, prevent duplicate repairs.
type archiveAnalysisAudit struct{ after pgtype.UUID }

func (a *archiveAnalysisAudit) tick(ctx context.Context, dbc *db.DatabaseConnection) (err error) {
	if dbc == nil || runtimecfg.Bool(ctx, "ml.paused") {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ctx, end := observability.Start(ctx, "ml.archive.audit")
	scanned, checked, queued, failures := 0, 0, 0, 0
	defer func() {
		trace.SpanFromContext(ctx).SetAttributes(attribute.Int("archive.scanned", scanned), attribute.Int("archive.checked", checked), attribute.Int("archive.queued", queued), attribute.Int("archive.errors", failures))
		end(err)
	}()
	if !a.after.Valid {
		a.after = pgtype.UUID{Valid: true}
	}
	q := dbc.Queries(ctx)
	rows, err := q.ArchiveAnalysisPage(ctx, &db.ArchiveAnalysisPageParams{AfterID: a.after, PageSize: auditBatch, Catchup: runtimecfg.Bool(ctx, "ml.catchup"), Speakers: diarize.Enabled(ctx), Sound: audioevents.Enabled(ctx)})
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		a.after = row.ID
		scanned++
		if !row.Inspect {
			continue
		}
		checked++
		priority := plugin.PriorityReleased
		if time.Since(row.CreatedAt.Time) < 24*time.Hour {
			priority = plugin.PriorityFresh
		}
		outcome, e := auditArchiveVideo(ctx, dbc, row.ID, priority)
		if e != nil {
			failures++
			slog.WarnContext(ctx, "archive coverage check failed", "video_id", row.ID.String(), "error", e)
		} else if outcome != "" {
			queued++
			attrs := []attribute.KeyValue{attribute.String("job.video_id", row.ID.String()), attribute.String("archive.action", outcome)}
			trace.SpanFromContext(ctx).AddEvent("archive.repair.queued", trace.WithAttributes(attrs...))
			slog.InfoContext(ctx, "queued archive repair", "video_id", row.ID.String(), "action", outcome)
		}
		if queued >= auditRepairLimit || checked >= 12 {
			return nil
		}
	}
	if len(rows) < auditBatch {
		a.after = pgtype.UUID{Valid: true}
	}
	return nil
}

func auditBlocked(jobs []*db.MlJob, kind string) bool {
	for _, j := range jobs {
		if j == nil || j.Kind != kind {
			continue
		}
		switch j.Status {
		case "cancelled", "paused", "queued", "processing", "waiting_model", "waiting_assets", "retry_wait":
			return true
		}
	}
	return false
}

// Preserve uploads and edited tracks. Only imported captions with no timing
// detail and at most two cues on a long recording qualify for replacement.
func collapsedImport(tr *db.VideoTranscript, duration float64) bool {
	if duration < 1800 || (tr.Source != transcription.SourceYTManual && tr.Source != transcription.SourceYTAuto) || len(tr.Cues) > 16384 || !captions.TranscriptHasSpeech(tr.Text, tr.Cues) {
		return false
	}
	var cues []struct {
		Start, End float64
		Edited     bool
		Words      []json.RawMessage
	}
	if json.Unmarshal(tr.Cues, &cues) != nil || len(cues) < 1 || len(cues) > 2 {
		return false
	}
	var seconds float64
	for _, c := range cues {
		if c.Edited || len(c.Words) > 0 {
			return false
		}
		seconds += max(0, c.End-c.Start)
	}
	return seconds < duration*.05 || seconds > duration*.5
}

func archiveCaptionRepair(tr *db.VideoTranscript, duration float64) (prompt, identity string) {
	if collapsedImport(tr, duration) {
		return transcription.ReplacePromptVersion, auditTrack + fmt.Sprint(tr.UpdatedAt.Time.UnixMicro())
	}
	// The ordinary gap pass keeps covered slices. Never infer a missing
	// interval from sparse speech on an already processed Whisper track.
	if tr.Source != transcription.SourceWhisper || duration <= 120 || verifiedWhisperCoverage(tr, duration) || bytes.Contains(tr.Cues, []byte(`"edited"`)) {
		return "", ""
	}
	_, planned := captionPlanArgs(tr.Coverage, tr.Text, tr.Cues, duration)
	if len(planned) == 0 {
		return "", ""
	}
	ranges, err := coverageRanges(planned)
	if err != nil || len(ranges) == 0 {
		return "", ""
	}
	start, _, ok := transcription.NextSlice(ranges, duration, transcription.SliceSeconds)
	if !ok {
		return "", ""
	}
	return "asr-v1:archive-coverage", fmt.Sprintf("%s%.0f:%.3f", auditGap, duration, start)
}

// Fence automatic repairs again at publication. Between scheduling and the
// first Whisper result a new imported track or an editor may have arrived.
// Later slices may continue only the same language's Whisper progress.
func guardArchiveCaptionWrite(ctx context.Context, q *db.Queries, job *db.MlJob, lang string) error {
	if job == nil || (!strings.HasPrefix(job.TranscriptHash, auditTrack) && !strings.HasPrefix(job.TranscriptHash, auditGap)) {
		return nil
	}
	if _, err := q.LockVideoForContext(ctx, job.VideoID); err != nil {
		return err
	}
	if err := q.LockTranscriptForContext(ctx, job.VideoID); err != nil {
		return err
	}
	tr, err := q.GetVideoTranscript(ctx, job.VideoID)
	if err != nil {
		return err
	}
	if lang != "" && !strings.EqualFold(language.Tag(tr.Lang).String(), lang) {
		return mlcore.ErrSuperseded
	}
	if tr.Source == transcription.SourceWhisper && !bytes.Contains(tr.Cues, []byte(`"edited"`)) {
		if strings.HasPrefix(job.TranscriptHash, auditGap) || len(transcription.ReplacementCoverage(tr.Source, tr.Coverage, tr.Cues)) > 0 {
			return nil
		}
	}
	if (tr.Source == transcription.SourceYTManual || tr.Source == transcription.SourceYTAuto) && job.TranscriptHash == auditTrack+fmt.Sprint(tr.UpdatedAt.Time.UnixMicro()) {
		return nil
	}
	return mlcore.ErrSuperseded
}

func archiveContextStale(jobs []*db.MlJob, sets []*db.ContextWindowSet) bool {
	var lastFill, lastSet time.Time
	for _, j := range jobs {
		if j != nil && j.Kind == plugin.KindTranscribe && j.Status == "succeeded" && !j.RepairTranscript && (j.RangeEnd != nil || strings.HasPrefix(j.TranscriptHash, auditGap) || strings.HasPrefix(j.TranscriptHash, auditTrack)) && j.UpdatedAt.Time.After(lastFill) {
			lastFill = j.UpdatedAt.Time
		}
	}
	for _, s := range sets {
		if s != nil && s.Status == "succeeded" && s.UpdatedAt.Time.After(lastSet) {
			lastSet = s.UpdatedAt.Time
		}
	}
	return lastFill.After(lastSet)
}

func auditArchiveVideo(ctx context.Context, dbc *db.DatabaseConnection, id pgtype.UUID, priority int32) (string, error) {
	q := dbc.Queries(ctx)
	v, err := q.GetVideoByID(ctx, id)
	if err != nil {
		return "", err
	}
	if v.IngestOpen || v.DurationSeconds == nil || *v.DurationSeconds <= 0 || v.VideoPath == nil || strings.TrimSpace(*v.VideoPath) == "" {
		return "", nil
	}
	jobs, err := q.ListMLJobsForVideo(ctx, id)
	if err != nil {
		return "", err
	}
	if auditBlocked(jobs, plugin.KindTranscribe) {
		return "", nil
	}
	tr, err := q.GetVideoTranscript(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	dur := float64(*v.DurationSeconds)
	p := &db.EnqueueArchiveAnalysisRepairParams{VideoID: id, Duration: *v.DurationSeconds, Priority: priority, TranscriptID: tr.ID, TranscriptUpdatedAt: tr.UpdatedAt}
	if prompt, key := archiveCaptionRepair(tr, dur); prompt != "" {
		p.Kind, p.PromptVersion, p.TranscriptHash = plugin.KindTranscribe, prompt, key
		return enqueueArchiveAudit(ctx, q, p, tr)
	}
	if !tr.AnalysisReady || !captions.TranscriptHasSpeech(tr.Text, tr.Cues) {
		return "", nil
	}
	if diarize.Enabled(ctx) {
		ok, err := speakerTurnsStored(ctx, q, id)
		if err != nil {
			return "", err
		}
		if !ok {
			if auditBlocked(jobs, plugin.KindDiarize) {
				return "", nil
			}
			out, err := diarize.EnqueueIfMissingOutcome(ctx, q, id, *v.VideoPath)
			if out.Status == "queued" {
				return plugin.KindDiarize, err
			}
			return "", err
		}
	}
	if audioevents.Enabled(ctx) {
		ok, err := soundEventsStored(ctx, q, id)
		if err != nil {
			return "", err
		}
		if !ok {
			if !audioEventsRuntimeReady.Load() || auditBlocked(jobs, plugin.KindAudioEvents) {
				return "", nil
			}
			out, err := audioevents.EnqueueIfMissingOutcome(ctx, q, id, *v.VideoPath)
			if out.Status == "queued" {
				return plugin.KindAudioEvents, err
			}
			return "", err
		}
	}
	if auditBlocked(jobs, plugin.KindContext) {
		return "", nil
	}
	coverage, err := contextwindow.MeasureVideo(ctx, q, id, tr.Cues, tr.Coverage)
	if err != nil {
		return "", err
	}
	if coverage.Ready {
		sets, err := q.ListContextWindowSetsForVideo(ctx, id)
		if err != nil {
			return "", err
		}
		if !archiveContextStale(jobs, sets) {
			return "", nil
		}
	}
	hash, err := q.GetTranscriptFingerprint(ctx, id)
	if err != nil {
		return "", err
	}
	// Keep the UUID suffix recognized by the ordinary demand sweep. The
	// transcript hash supplies a new identity only after the evidence changes.
	p.Kind, p.PromptVersion, p.TranscriptHash = plugin.KindContext, mlcore.PromptVersion+":retry:"+id.String(), hash
	return enqueueArchiveAudit(ctx, q, p, tr)
}

func enqueueArchiveAudit(ctx context.Context, q *db.Queries, p *db.EnqueueArchiveAnalysisRepairParams, tr *db.VideoTranscript) (string, error) {
	// A replacement must never be visible to a worker before the original
	// imported track has a restore point.
	write, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if p.PromptVersion == transcription.ReplacePromptVersion {
		if _, err := write.LockVideoForContext(ctx, p.VideoID); err != nil {
			return "", err
		}
		if err := write.LockTranscriptRepair(ctx, p.VideoID); err != nil {
			return "", err
		}
	}
	n, err := write.EnqueueArchiveAnalysisRepair(ctx, p)
	if err != nil || n == 0 {
		return "", err
	}
	if p.PromptVersion == transcription.ReplacePromptVersion {
		job, err := write.GetMLJobByKey(ctx, &db.GetMLJobByKeyParams{VideoID: p.VideoID, Kind: p.Kind, TranscriptHash: p.TranscriptHash})
		if err != nil {
			return "", err
		}
		if err = write.BackupTranscriptRepair(ctx, &db.BackupTranscriptRepairParams{VideoID: p.VideoID, JobID: job.ID, Lang: tr.Lang}); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return p.PromptVersion, nil
}
