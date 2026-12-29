package encode

import (
	"cmp"
	"context"
	"errors"

	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
)

// Only a preflight failure with concrete source occurrences can start a
// recognition job. Signal failures and render failures use their own paths.
type exportTimingError struct {
	error
	words []FailedWord
	focus transcription.RepairRange
}

// A short line can finish in the next cue. Include that line in the
// recognition input instead of cutting off its last syllable. Keep a speaker
// change inside one clip when the stored line contains overlapping dialogue.
func focusedExportPassage(cues []storedCue, at float64) transcription.RepairRange {
	for i, c := range cues {
		if at < c.Start || at >= c.End || c.End <= c.Start {
			continue
		}
		first, last := i, i
		for last+1 < len(cues) && cues[last].End-c.Start < 6 {
			next := cues[last+1]
			if next.Start < cues[last].End || next.Start > cues[last].End+1 || next.End <= next.Start || next.End-c.Start > 15 {
				break
			}
			last++
		}
		if first > 0 && cues[last].End-c.Start < 6 && cues[first-1].End <= c.Start && cues[first-1].End >= c.Start-1 {
			first--
		}
		r := transcription.RepairRange{Start: cues[first].Start, End: cues[last].End}
		if r.End-r.Start < 4 || r.End-r.Start > 20 || r.Validate() != nil || (first > 0 && cues[first-1].End > r.Start) || (last+1 < len(cues) && cues[last+1].Start < r.End) {
			break
		}
		return r
	}
	return transcription.RepairRange{}
}

func exportPassage(words []FailedWord, duration float64) (transcription.RepairRange, bool) {
	return transcription.ExportPassage(words, duration)
}

// Commit the dependency and its lease-fenced export together. The ML worker
// checks all frozen censor options before publishing a backed-up replacement.
// No export attempt is refunded, and an already-tried occurrence never loops.
func queueExportPassage(ctx context.Context, q *db.Queries, id pgtype.UUID, owner string, timing *exportTimingError) (pgtype.UUID, error) {
	words := timing.words
	var none, source pgtype.UUID
	if len(words) == 0 || !id.Valid || owner == "" || source.Scan(words[0].VideoID) != nil || !source.Valid {
		return none, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	ctx, span := otel.Tracer("rewind/encode").Start(ctx, "export.timing.repair")
	defer span.End()
	span.SetAttributes(attribute.String("job.id", id.String()), attribute.String("job.video_id", source.String()))
	write, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return none, err
	}
	defer tx.Rollback(ctx)
	if _, err = write.LockExportPassageSource(ctx, source); errors.Is(err, pgx.ErrNoRows) {
		return none, nil
	} else if err != nil {
		return none, err
	}

	state, err := transcription.LoadRangeState(ctx, write, source)
	if err != nil {
		return none, err
	}
	if state.DurationSeconds == nil || state.Fingerprint == "" {
		return none, nil
	}
	// A lingering dispute in the first passage must not prevent verification
	// of a different passage. Source order also groups words across jump cuts.
	ordered := slices.Clone(words)
	ordered = slices.DeleteFunc(ordered, func(w FailedWord) bool {
		return w.VideoID != words[0].VideoID || !(w.SourceTime >= 0 && w.SourceTime < float64(*state.DurationSeconds))
	})
	slices.SortStableFunc(ordered, func(a, b FailedWord) int { return cmp.Compare(a.SourceTime, b.SourceTime) })
	var dependency pgtype.UUID
	shared := false
	for i, w := range ordered[:min(len(ordered), 64)] {
		if i > 0 && w.SourceTime == ordered[i-1].SourceTime {
			continue
		}
		prior, err := write.FindExportPassageRepair(ctx, &db.FindExportPassageRepairParams{
			VideoID: source, ExportID: id, TranscriptHash: state.Fingerprint, PassageStart: w.SourceTime, PassageEnd: w.SourceTime,
		})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if state.Busy {
				continue
			}
			r, ok := exportPassage(ordered[i:], float64(*state.DurationSeconds))
			if !ok {
				continue
			}
			if f := timing.focus; len(words) == 1 && f.Start <= w.SourceTime && w.SourceTime < f.End && f.End <= float64(*state.DurationSeconds) && f.End-f.Start <= 20 && f.Validate() == nil {
				r = f
			}
			span.SetAttributes(attribute.Float64("repair.seconds", r.End-r.Start))
			plan, err := r.Plan(source, state)
			if err != nil {
				return none, err
			}
			transcription.MarkExportPassageRepair(plan)
			job, err := write.EnqueueGenerationRetry(ctx, plan)
			if err != nil {
				return none, err
			}
			dependency = job.ID
		case err != nil:
			return none, err
		case prior.Status == "queued" || prior.Status == "processing" || prior.Status == "retry_wait":
			dependency, shared = prior.ID, true
		case prior.Status == "succeeded" || prior.Status == "failed" || prior.Status == "superseded":
			continue
		default:
			return none, nil
		}
		span.SetAttributes(attribute.Int("repair.skipped_words", i))
		break
	}
	if !dependency.Valid {
		return none, nil
	}
	n, err := write.ParkStitchExport(ctx, &db.ParkStitchExportParams{
		ID: id, LockedBy: &owner, DependsOn: dependency, HoldReason: "Checking disputed source words",
	})
	if err != nil || n != 1 {
		return none, err
	}
	if err := tx.Commit(ctx); err != nil {
		return none, err
	}
	span.SetAttributes(attribute.String("ml.job.id", dependency.String()), attribute.Bool("repair.shared", shared))
	return dependency, nil
}
