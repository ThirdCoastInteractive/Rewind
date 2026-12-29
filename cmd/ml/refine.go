package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/analysistimeline"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/waveform"
)

func handleRefineBoundaries(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob) error {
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
	if err = q.LockTranscriptForContext(ctx, job.VideoID); err != nil {
		return err
	}
	hash, err := q.GetTranscriptFingerprint(ctx, job.VideoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: transcript fingerprint missing")
		}
		return err
	}
	if job.TranscriptHash != "" && hash != job.TranscriptHash {
		return mlcore.ErrSuperseded
	}
	timeline, err := loadAnalysisTimeline(ctx, q, job.VideoID)
	if err != nil {
		return err
	}
	if job.InputHash != "" && timeline.Fingerprint != job.InputHash {
		return mlcore.ErrSuperseded
	}
	rows, err := q.ListContextWindowsByVideo(ctx, job.VideoID)
	if err != nil {
		return fmt.Errorf("list windows: %w", err)
	}
	video, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		return err
	}
	path, cleanup := resolveVideoPath(ctx, video, envOr("DOWNLOADS_DIR", "/downloads"))
	if cleanup != nil {
		defer cleanup()
	}
	zones, err := deadzone.Spans(ctx, q, job.VideoID)
	if err != nil {
		return err
	}
	var peaks []int16
	if path != "" && !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		if b, e := os.ReadFile(filepath.Join(filepath.Dir(path), "waveform", "peaks.i16")); e == nil {
			peaks = waveform.DecodeI16LE(b)
		}
	}
	for _, r := range rows {
		if r == nil || r.Stale || r.OverrideBounds || r.Origin != "generated" || r.Kind != "short" {
			continue
		}
		originalStart, originalEnd := r.StartTs, r.EndTs
		if r.GeneratedStartTs != nil && r.GeneratedEndTs != nil {
			originalStart, originalEnd = *r.GeneratedStartTs, *r.GeneratedEndTs
		}
		if deadzone.PointInside((originalStart+originalEnd)/2, zones) {
			continue
		}
		if _, _, spanOK := deadzone.ClipSpan(originalStart, originalEnd, zones); !spanOK {
			continue
		}
		semStart, semEnd, ok := cueSpan(timeline.Cues, int(r.CueStart), int(r.CueEnd))
		if !ok {
			if err := setShortRefinementReason(ctx, q, r.ID, "kept_original_missing_cue_span"); err != nil {
				return err
			}
			continue
		}
		start, end, quality, reason, ok := refineShortBounds(originalStart, originalEnd, semStart, semEnd, timeline.Turns, timeline.Events, peaks, video.DurationSeconds)
		if !ok {
			if err := setShortRefinementReason(ctx, q, r.ID, reason); err != nil {
				return err
			}
			continue
		}
		if len(zones) > 0 {
			clippedStart, clippedEnd, clipped := deadzone.ClipSpan(start, end, zones)
			if !clipped {
				continue
			}
			start, end = clippedStart, clippedEnd
		}
		if start == originalStart && end == originalEnd && reason == "unchanged" {
			continue
		}
		updated, err := q.UpdateRefinedShortBounds(ctx, &db.UpdateRefinedShortBoundsParams{ID: r.ID, StartTs: start, EndTs: end, BoundaryQuality: quality, BoundaryReason: reason})
		if err != nil {
			return err
		}
		if updated != 1 {
			if err := setShortRefinementReason(ctx, q, r.ID, "kept_original_parent_limit"); err != nil {
				return err
			}
			continue
		}
	}
	if err := enqueueClipJudgment(ctx, q, job.VideoID, hash, timeline.Fingerprint); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func cueSpan(cues []analysistimeline.Cue, startID, endID int) (float64, float64, bool) {
	lo, hi := 0.0, 0.0
	foundLo, foundHi := false, false
	for _, c := range cues {
		if c.ID == startID {
			lo = c.Start
			foundLo = true
		}
		if c.ID == endID {
			hi = c.End
			foundHi = true
		}
	}
	return lo, hi, foundLo && foundHi && hi > lo
}

func refineShortBounds(generatedStart, generatedEnd, semanticStart, semanticEnd float64, turns []analysistimeline.Turn, events []analysistimeline.Event, peaks []int16, duration *int32) (float64, float64, string, string, bool) {
	start, end := generatedStart, generatedEnd
	if start > semanticStart {
		start = semanticStart
	}
	if end < semanticEnd {
		end = semanticEnd
	}
	reason := "cue_span_preserved"
	quality := "cue"
	if len(peaks) > 0 {
		starts := waveform.Suggest(peaks, waveform.DefaultBucketSeconds, generatedStart-0.12, 2, 0, 3)
		for _, c := range starts {
			if c.TimeSeconds <= semanticStart && generatedStart-c.TimeSeconds <= 2 {
				start = c.TimeSeconds
				quality = "waveform"
				reason = "waveform_leadin"
				break
			}
		}
		ends := waveform.Suggest(peaks, waveform.DefaultBucketSeconds, semanticEnd+0.2, 2, 0, 3)
		for _, c := range ends {
			if c.TimeSeconds >= semanticEnd && c.TimeSeconds-semanticEnd <= 2 {
				end = c.TimeSeconds
				quality = "waveform"
				reason = "waveform_tail"
				break
			}
		}
	}
	for _, e := range events {
		kind := strings.ToLower(e.Kind)
		if (kind == "laugh" || kind == "laughter" || kind == "reaction" || kind == "applause") && e.ScorePeak >= 0.35 && e.Start >= semanticEnd && e.Start-semanticEnd <= 3 && e.End > end && e.End-semanticEnd <= 3 {
			end = e.End + 0.2
			if end-semanticEnd > 3 {
				end = semanticEnd + 3
			}
			reason = "audio_reaction_extension"
		}
	}
	for _, t := range turns {
		if t.Start < start && start < t.End {
			start = t.Start
			reason = "speaker_turn_preserved"
		}
		if t.Start < end && end < t.End {
			end = t.End
			reason = "speaker_turn_preserved"
		}
	}
	maxEnd := semanticEnd + 3
	if duration != nil && float64(*duration) > 0 && maxEnd > float64(*duration) {
		maxEnd = float64(*duration)
	}
	if start > semanticStart || end < semanticEnd {
		return generatedStart, generatedEnd, "cue", "kept_original_semantic_span", false
	}
	if generatedStart-start > 2.001 || end-generatedEnd > 3.001 || end > maxEnd+0.001 {
		return generatedStart, generatedEnd, "cue", "kept_original_extension_limit", false
	}
	if duration != nil && end > float64(*duration) {
		end = float64(*duration)
	}
	if start < 0 || end <= start || end-start < mlcore.MinShortSeconds || end-start > mlcore.MaxShortSeconds {
		return generatedStart, generatedEnd, "cue", "kept_original_duration_limit", false
	}
	for _, t := range turns {
		if t.Start < start && start < t.End || t.Start < end && end < t.End {
			return generatedStart, generatedEnd, "cue", "kept_original_speaker_activity", false
		}
	}
	if start == generatedStart && end == generatedEnd {
		return start, end, quality, "unchanged", true
	}
	return start, end, quality, reason, true
}

func setShortRefinementReason(ctx context.Context, q *db.Queries, id pgtype.UUID, reason string) error {
	_, err := q.SetShortRefinementReason(ctx, &db.SetShortRefinementReasonParams{ID: id, BoundaryReason: reason})
	return err
}
