package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/text/language"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/observability"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/internal/wordalign"
	"thirdcoast.systems/rewind/pkg/censor"
)

type timingReport struct {
	Dependency string                    `json:"dependency"`
	Revision   int64                     `json:"project_revision"`
	Resolved   int                       `json:"resolved"`
	Remaining  int                       `json:"remaining"`
	Reason     string                    `json:"reason"`
	Targets    []censor.TimingResolution `json:"targets"`
}

type timingSource struct {
	cues         []censor.RichCue
	measurements *wordalign.SourceMeasurements
}

func loadTimingSource(ctx context.Context, q *db.Queries, id pgtype.UUID) (timingSource, error) {
	var source timingSource
	video, err := q.GetVideoByID(ctx, id)
	if err != nil {
		return source, err
	}
	if video.VideoPath == nil || video.IngestOpen {
		return source, nil
	}
	tr, err := q.GetVideoTranscript(ctx, id)
	if err != nil {
		return source, err
	}
	source.measurements = wordalign.OpenMeasurements(*video.VideoPath, language.Tag(tr.Lang).String())
	source.cues, err = censor.LoadRich(tr.Cues)
	return source, err
}

func frozenTimingTargets(row *db.HeldExportsForTimingJobRow) ([]censor.TimingTarget, censor.Options) {
	var r struct {
		Enabled     bool                  `json:"enabled"`
		Failed      []censor.TimingTarget `json:"failed_words"`
		Unaligned   []censor.TimingTarget `json:"unaligned_words"`
		Unconfirmed []censor.TimingTarget `json:"unconfirmed_words"`
	}
	var opt censor.Options
	if json.Unmarshal(row.CensorResult, &r) != nil || !r.Enabled || len(r.Failed) > 0 ||
		json.Unmarshal([]byte(row.CensorOptions), &opt) != nil || !opt.Enabled {
		return nil, opt
	}
	opt.Normalize()
	return append(r.Unaligned, r.Unconfirmed...), opt
}

func inPassage(job *db.MlJob, t censor.TimingTarget) bool {
	return job.RangeStart != nil && job.RangeEnd != nil && t.VideoID == job.VideoID.String() &&
		t.SourceTime >= *job.RangeStart && t.SourceTime <= *job.RangeEnd
}

func nearDispute(cue censor.RichCue, targets []censor.TimingTarget) bool {
	for _, t := range targets {
		if t.SourceTime >= cue.Start-1 && t.SourceTime <= cue.End+1 {
			return true
		}
	}
	return false
}

// Run after the GPU is released but before the heartbeat stops. Neither
// alignment inference nor a cache miss is allowed to extend the finish transaction.
func warmHeldTimings(ctx context.Context, q *db.Queries, job *db.MlJob) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	rows, err := q.HeldExportsForTimingJob(ctx, job.ID)
	if err != nil || len(rows) == 0 {
		return
	}
	source, err := loadTimingSource(ctx, q, job.VideoID)
	if err != nil || source.measurements == nil {
		return
	}
	cold := 0
	for _, row := range rows {
		words, opt := frozenTimingTargets(row)
		words = slices.DeleteFunc(words, func(t censor.TimingTarget) bool { return !inPassage(job, t) })
		if len(words) == 0 {
			continue
		}
		for i, cue := range source.cues {
			if ctx.Err() != nil || cold >= 32 {
				return
			}
			if !nearDispute(cue, words) || len(censor.WordHits([]censor.RichCue{cue}, opt)) == 0 {
				continue
			}
			if _, ok := source.measurements.Cached(source.cues, i, opt); ok {
				continue
			}
			cold++
			if _, _, err := source.measurements.Apply(ctx, source.cues, i, opt, true); err != nil {
				slog.WarnContext(ctx, "measurement unavailable before finishing export repair", "job_id", job.ID.String(), "error", err)
				return
			}
		}
	}
}

func evaluateTimingReport(job *db.MlJob, row *db.HeldExportsForTimingJobRow, source timingSource) timingReport {
	report := timingReport{Dependency: job.ID.String(), Revision: row.ProjectRevision}
	targets, opt := frozenTimingTargets(row)
	if len(targets) == 0 || len(targets) > 128 {
		report.Reason = "missing or unsupported frozen timing evidence"
		return report
	}
	var evidence []censor.RichCue
	for i, cue := range source.cues {
		if !nearDispute(cue, targets) || len(censor.WordHits([]censor.RichCue{cue}, opt)) == 0 {
			continue
		}
		measured, _ := source.measurements.Cached(source.cues, i, opt)
		evidence = append(evidence, measured)
	}
	report.Targets = censor.ResolveTimingTargets(targets, censor.WordHits(evidence, opt))
	checked := false
	for i := range report.Targets {
		r := &report.Targets[i]
		if r.Target.VideoID != job.VideoID.String() {
			*r = censor.TimingResolution{Target: r.Target, Reason: "different source requires verification"}
		}
		checked = checked || inPassage(job, r.Target)
		if r.Resolved {
			report.Resolved++
		} else {
			report.Remaining++
		}
	}
	if !checked {
		report.Reason = "dependency range does not cover a disputed occurrence"
	}
	return report
}

func (r timingReport) diagnostic() string {
	if r.Reason != "" {
		return "source timing repair: " + r.Reason
	}
	for _, v := range r.Targets {
		if !v.Resolved {
			return fmt.Sprintf("censor preflight: unconfirmed source timing (%d), first at export %.3fs, source %s %.3fs. %s. Confirmed %d of %d disputed placements.", r.Remaining, v.Target.ExportTime, v.Target.VideoID, v.Target.SourceTime, v.Reason, r.Resolved, len(r.Targets))
		}
	}
	return ""
}

// Recheck all previous targets on each pass. Only progress on the current
// passage permits another passage, with at most three dependencies per export.
func (r timingReport) next(job *db.MlJob, row *db.HeldExportsForTimingJobRow) []censor.TimingTarget {
	if r.Reason != "" || r.Remaining == 0 || r.Resolved == 0 || row.PriorPassages >= 2 || row.Attempts >= 4 {
		return nil
	}
	var pending []censor.TimingTarget
	for _, v := range r.Targets {
		if v.Resolved {
			continue
		}
		if inPassage(job, v.Target) || v.Target.VideoID != job.VideoID.String() {
			return nil
		}
		pending = append(pending, v.Target)
	}
	slices.SortFunc(pending, func(a, b censor.TimingTarget) int { return cmp.Compare(a.SourceTime, b.SourceTime) })
	return pending
}

func chainTimingPassage(ctx context.Context, q *db.Queries, job *db.MlJob, row *db.HeldExportsForTimingJobRow, targets []censor.TimingTarget) (bool, error) {
	if _, err := q.LockExportPassageSource(ctx, job.VideoID); errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	state, err := transcription.LoadRangeState(ctx, q, job.VideoID)
	if err != nil {
		return false, err
	}
	at := targets[0].SourceTime
	prior, err := q.FindExportPassageRepair(ctx, &db.FindExportPassageRepairParams{VideoID: job.VideoID, ExportID: row.ID, TranscriptHash: state.Fingerprint, PassageStart: at, PassageEnd: at})
	var id pgtype.UUID
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if state.Busy || state.DurationSeconds == nil || state.Fingerprint == "" {
			return false, nil
		}
		r, ok := transcription.ExportPassage(targets, float64(*state.DurationSeconds))
		if !ok {
			return false, nil
		}
		plan, err := r.Plan(job.VideoID, state)
		if err != nil {
			return false, err
		}
		transcription.MarkExportPassageRepair(plan)
		next, err := q.EnqueueGenerationRetry(ctx, plan)
		if err != nil {
			return false, err
		}
		id = next.ID
	case err != nil:
		return false, err
	case prior.Status == "queued" || prior.Status == "processing" || prior.Status == "retry_wait":
		id = prior.ID
	default:
		return false, nil
	}
	n, err := q.ChangeExportTimingDependency(ctx, &db.ChangeExportTimingDependencyParams{ID: row.ID, PriorJob: job.ID, NextJob: id, Reason: "Checking disputed source words"})
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, errors.New("export dependency moved while changing passage")
	}
	return true, nil
}

func resolveHeldTimings(ctx context.Context, q *db.Queries, job *db.MlJob, status string) (err error) {
	ctx, end := observability.Start(ctx, "export.timing.resolve", attribute.String("ml.job.id", job.ID.String()), attribute.String("job.video_id", job.VideoID.String()))
	defer func() { end(err) }()
	if _, err = q.LockVideoForContext(ctx, job.VideoID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err = q.LockTranscriptRepair(ctx, job.VideoID); err != nil {
		return err
	}
	rows, err := q.HeldExportsForTimingJob(ctx, job.ID)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return q.DetachStoppedTimingExports(ctx, job.ID)
	}
	source, err := loadTimingSource(ctx, q, job.VideoID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) && !errors.As(err, new(*json.SyntaxError)) && !errors.As(err, new(*json.UnmarshalTypeError)) {
			return err
		}
		source = timingSource{}
	}
	for _, row := range rows {
		report := evaluateTimingReport(job, row, source)
		if source.measurements == nil {
			report.Reason = "current source unavailable"
		}
		if status != "succeeded" && !(status == "failed" && report.Remaining > 0) {
			report.Reason = "dependency " + status
		}
		if row.Attempts >= 5 {
			report.Reason = "export attempt limit reached"
		}
		kind := "timing_checked"
		if next := report.next(job, row); status == "succeeded" && len(next) > 0 {
			linked, err := chainTimingPassage(ctx, q, job, row, next)
			if err != nil {
				return err
			}
			if linked {
				kind = "timing_next"
			}
		}
		raw, err := json.Marshal(report)
		if err != nil {
			return err
		}
		if kind != "timing_next" {
			n, err := q.ResolveHeldTimingExport(ctx, &db.ResolveHeldTimingExportParams{JobID: row.ID, Dependency: job.ID, Reason: report.diagnostic(), Report: raw, Wake: report.Reason == "" && report.Remaining == 0})
			if err != nil {
				return err
			}
			if n == 0 {
				continue
			}
		}
		if err := q.InsertStitchJobEvent(ctx, &db.InsertStitchJobEventParams{JobID: row.ID, Kind: kind, Detail: string(raw), AuthorKind: "bot"}); err != nil {
			return err
		}
		trace.SpanFromContext(ctx).AddEvent(kind, trace.WithAttributes(attribute.String("job.id", row.ID.String()), attribute.Int("timing.resolved", report.Resolved), attribute.Int("timing.remaining", report.Remaining)))
	}
	return q.DetachStoppedTimingExports(ctx, job.ID)
}
