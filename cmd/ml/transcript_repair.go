package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/text/language"

	"thirdcoast.systems/rewind/cmd/ml/internal/mlcore"
	"thirdcoast.systems/rewind/internal/clipready"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/censor"
)

var errTranscriptRepairRejected = errors.New("passage re-transcription needs source review")

// An abrupt server disconnect during DTW can recur on exactly the same
// audio. Change the recognition windows on retry, without moving either
// end of the splice or cutting through a saved word.
func repairSliceEnd(cues []captions.Cue, start, end float64, retryEOF bool) float64 {
	if !retryEOF || end-start < 12 {
		return min(start+300, end)
	}
	target := start + min(16, (end-start)/2)
	best := min(start+300, end)
	lastEnd := start
	for _, c := range cues {
		if c.Start > start+24 {
			break
		}
		if c.Start >= start+6 && end-c.Start >= 6 && c.Start >= lastEnd && math.Abs(c.Start-target) < math.Abs(best-target) {
			best = c.Start
		}
		lastEnd = max(lastEnd, c.End)
	}
	return best
}

func passageCensorOptions(ctx context.Context, q *db.Queries, job *db.MlJob) ([]censor.Options, []*db.HeldExportsForTimingJobRow, error) {
	if !transcription.IsExportPassageRepair(job) {
		return nil, nil, nil
	}
	held, err := q.HeldExportsForTimingJob(ctx, job.ID)
	if err != nil {
		return nil, nil, err
	}
	if len(held) == 0 {
		return nil, nil, fmt.Errorf("%w: export no longer needs this passage", mlcore.ErrSuperseded)
	}
	options, err := heldCensorOptions(ctx, held)
	return options, held, err
}

func handleTranscriptRepair(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, videoPath string) error {
	if job.RangeStart == nil || job.RangeEnd == nil {
		return fmt.Errorf("repair needs an audio range")
	}
	q := dbc.Queries(ctx)
	// Backup, replacement and context enqueue commit together. A worker replay
	// after that commit must not re-transcribe or enqueue another generation.
	published, err := q.TranscriptRepairPublished(ctx, job.ID)
	if err != nil {
		return err
	}
	if published {
		return nil
	}
	options, held, err := passageCensorOptions(ctx, q, job)
	if err != nil {
		return err
	}
	old, err := q.GetVideoTranscript(ctx, job.VideoID)
	if err != nil {
		return err
	}
	duration, err := q.VideoDurationSeconds(ctx, job.VideoID)
	if err != nil {
		return err
	}
	if !repairTranscriptComplete(float64(duration), old) {
		return fmt.Errorf("range repair requires an existing complete transcript")
	}
	scratch, err := os.MkdirTemp("", "rewind-repair-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch) // Only newly created temporary ASR output.
	cfg := loadWhisperConfig(ctx)
	base, _ := language.Tag(old.Lang).Base()
	cfg.Language = base.String()
	if cfg.Language == "und" {
		cfg.Language = "auto"
	}
	cfg.Translate = false
	cfg.ResetTextContext = true
	readPassage := func(start, end float64, cfg whisperConfig) ([]captions.Cue, error) {
		path, _, err := generateCaptionsWithWhisperConfig(ctx, videoPath, job.VideoID.String(), scratch, cfg, start, end)
		if err != nil {
			return nil, err
		}
		doc, err := readCaptionOutput(path, filepath.Join(scratch, job.VideoID.String()+".repair.vtt"))
		if err != nil {
			return nil, err
		}
		var cues []captions.Cue
		for _, cue := range doc.Cues {
			cue = offsetRepairCue(cue, start, end)
			if cue.End > cue.Start {
				cues = append(cues, cue)
			}
		}
		return cues, nil
	}
	recognize := func(start, end float64) ([]captions.Cue, error) { return readPassage(start, end, cfg) }
	var replacement []captions.Cue
	start, end := *job.RangeStart, *job.RangeEnd
	var previous []captions.Cue
	if err := json.Unmarshal(old.Cues, &previous); err != nil {
		return err
	}
	retryEOF := strings.Contains(job.LastError, "whisper pool is down") && strings.HasSuffix(strings.TrimSpace(job.LastError), "EOF")
	for s := start; s < end; {
		next := repairSliceEnd(previous, s, end, retryEOF)
		cues, err := recognize(s, next)
		if err != nil {
			return err
		}
		replacement = append(replacement, cues...)
		s = next
		if end-s <= 24 {
			retryEOF = false
		}
	}
	if len(replacement) == 0 {
		return fmt.Errorf("%w: repair recognized no speech; original transcript retained", errTranscriptRepairRejected)
	}
	var raw, checkpoint []byte
	text := old.Text
	guard := transcription.RejectUnsafeReplacement(previous, replacement, start, end, options...)
	index := -1
	var event captions.Cue
	if guard == nil || errors.Is(guard, transcription.ErrErasedFlag) {
		pair, disputed := disputedRepeat(previous, replacement, start, end)
		if disputed && guard == nil {
			guard = errDisputedRepeat
		}
		if pair >= 0 {
			first, last := previous[pair].Start, previous[pair+1].End
			joint := replacement
			if start != first || end != last {
				joint, err = recognize(first, last)
				if err != nil {
					return err
				}
			}
			slot, confirmed, err := confirmDuplicateEvent(previous[pair:pair+2], joint, recognize)
			if err != nil {
				return err
			}
			if slot >= 0 {
				index, event = pair+slot, confirmed
			}
		}
	}
	switch {
	case index >= 0:
		var cues []json.RawMessage
		if err := json.Unmarshal(old.Cues, &cues); err != nil {
			return err
		}
		cues[index], err = json.Marshal(event)
		if err != nil {
			return err
		}
		raw, err = json.Marshal(cues)
		previous[index] = event
		text = captions.PlainText(previous)
		checkpoint, _ = json.Marshal(map[string]any{"repair_result": "confirmed_non_speech", "cue_start": event.Start, "cue_end": event.End})
	case guard == nil:
		if err := checkRepairWordBounds(replacement, start, end); err != nil {
			return fmt.Errorf("%w: %w", errTranscriptRepairRejected, err)
		}
		raw, text, err = spliceTranscriptRepair(old.Cues, previous, replacement, start, end)
	case errors.Is(guard, transcription.ErrErasedFlag):
		var changed int
		raw, changed, err = retimeMatchingWords(old.Cues, previous, replacement, start, end)
		if err != nil {
			return err
		}
		if changed == 0 {
			raw = old.Cues
		}
		var compounds int
		raw, compounds, err = retimeSplitFlags(ctx, videoPath, cfg.Language, raw, previous, replacement, start, end, options)
		if err != nil {
			return err
		}
		changed += compounds
		if len(held) > 0 && cfg.Language == "en" {
			var verified int
			raw, verified, err = verifyHeldDisputes(ctx, job, held, raw, previous, videoPath, measureVoice)
			if err != nil {
				return err
			}
			changed += verified
		}
		// Older queued repairs may have no frozen occurrence list.
		if len(options) > 0 && !hasHeldTimingReport(held) && end-start <= 20 && cfg.Language == "en" {
			var verified int
			contextRead := func() ([]captions.Cue, error) {
				strong := cfg
				strong.Model, strong.DTWModel, strong.Device, strong.Prompt = "large-v3", "large.v3", "cpu", ""
				strong.Threads = min(8, max(2, cfg.Threads))
				if _, e := requireWhisperModel(strong); errors.Is(e, mlcore.ErrWaitingModel) {
					return nil, nil
				}
				return readPassage(max(0, math.Floor(start)-9), min(float64(duration), math.Ceil(end)+3), strong)
			}
			raw, verified, err = verifyDisputedWords(ctx, raw, previous, start, end, videoPath, options, contextRead)
			if err != nil {
				return err
			}
			changed += verified
		}
		if changed == 0 {
			return fmt.Errorf("%w: %w", errTranscriptRepairRejected, guard)
		}
		checkpoint, _ = json.Marshal(map[string]any{"repair_result": "timing_only", "words_retimed": changed, "text_retained_reason": guard.Error()})
	default:
		return fmt.Errorf("%w: %w", errTranscriptRepairRejected, guard)
	}
	if err != nil {
		return err
	}
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
		return leaseLost(err)
	}
	options, _, err = passageCensorOptions(ctx, q, job)
	if err != nil {
		return err
	}
	if len(options) > 0 && index < 0 && guard == nil {
		if err := transcription.RejectUnsafeReplacement(previous, replacement, start, end, options...); err != nil {
			return fmt.Errorf("%w: %w", errTranscriptRepairRejected, err)
		}
	}
	if _, err = q.LockVideoForContext(ctx, job.VideoID); err != nil {
		return err
	}
	if err = q.LockTranscriptRepair(ctx, job.VideoID); err != nil {
		return err
	}
	if transcription.IsExportPassageRepair(job) {
		// Another passage may have finished between enqueue and claim. Only
		// publish over the exact transcript this bounded recognition read.
		current, err := q.GetVideoTranscript(ctx, job.VideoID)
		if err != nil {
			return err
		}
		if current.ID != old.ID || current.Text != old.Text || !bytes.Equal(current.Cues, old.Cues) {
			return errors.New("transcript changed during passage repair; retry against current cues")
		}
	} else {
		hash, err := q.GetTranscriptFingerprint(ctx, job.VideoID)
		if err != nil {
			return err
		}
		if hash != job.TranscriptHash {
			return fmt.Errorf("transcript changed during repair; original retained, request repair again")
		}
	}
	if len(checkpoint) > 0 {
		rows, err := q.UpdateMLJobProgress(ctx, &db.UpdateMLJobProgressParams{ID: job.ID, LeaseToken: job.LeaseToken, Checkpoint: checkpoint})
		if err != nil {
			return err
		}
		if rows != 1 {
			return fmt.Errorf("repair lost its lease before publishing")
		}
	}
	if err := q.BackupTranscriptRepair(ctx, &db.BackupTranscriptRepairParams{JobID: job.ID, VideoID: job.VideoID, Lang: old.Lang}); err != nil {
		return err
	}
	n, err := q.ReplaceTranscriptCues(ctx, &db.ReplaceTranscriptCuesParams{VideoID: job.VideoID, Lang: old.Lang, Text: text, Cues: raw})
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("transcript missing during repair")
	}
	refresh, err := contextwindow.EnqueueRetry(ctx, q, job.VideoID, job.RetryInstructions)
	if err != nil {
		return err
	}
	if err := q.CoalesceRepairChapters(ctx, refresh.ID); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if e := maybeEnqueueDiarize(ctx, dbc, job.VideoID); e != nil {
		slog.Warn("enqueue diarize", "video_id", uuidString(job.VideoID), "error", e)
	}
	return nil
}

// Keep the original JSON outside the repair. Re-encoding every cue as a
// captions.Cue would discard alignment receipts and source-specific metadata.
func spliceTranscriptRepair(original []byte, previous, replacement []captions.Cue, start, end float64) ([]byte, string, error) {
	var saved []json.RawMessage
	if err := json.Unmarshal(original, &saved); err != nil {
		return nil, "", err
	}
	if len(saved) != len(previous) {
		return nil, "", fmt.Errorf("source cue count changed before splice")
	}
	type item struct {
		cue captions.Cue
		raw json.RawMessage
	}
	items := make([]item, 0, len(previous)+len(replacement))
	var affected []captions.Cue
	for i, cue := range previous {
		if cue.End <= start || cue.Start >= end {
			items = append(items, item{cue, saved[i]})
		} else {
			affected = append(affected, cue)
		}
	}
	for _, cue := range transcription.ReplaceRange(affected, replacement, start, end) {
		raw, err := json.Marshal(cue)
		if err != nil {
			return nil, "", err
		}
		items = append(items, item{cue, raw})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].cue.Start < items[j].cue.Start })
	cues := make([]captions.Cue, len(items))
	rawCues := make([]json.RawMessage, len(items))
	for i, it := range items {
		cues[i], rawCues[i] = it.cue, it.raw
	}
	raw, err := json.Marshal(rawCues)
	return raw, captions.PlainText(cues), err
}

func repairTranscriptComplete(duration float64, transcript *db.VideoTranscript) bool {
	if transcript == nil {
		return false
	}
	return clipready.TranscriptCoverage(duration, transcript.Coverage, transcript.Cues, nil).Complete
}

// A short recognition window can produce a trailing line beyond the
// audio provided. Clipping the cue end alone leaves the invented words
// in its text. Reject the splice, retaining the original recording and
// transcript, rather than clipping word times to fit the window.
func checkRepairWordBounds(cues []captions.Cue, start, end float64) error {
	for _, cue := range cues {
		for _, w := range cue.Words {
			if w.Start >= end+.25 || w.End > 0 && w.End <= start-.25 {
				return fmt.Errorf("word outside repair audio [%.3f, %.3f] at %.3f; original transcript retained", start, end, w.Start)
			}
		}
	}
	return nil
}

func offsetRepairCue(cue captions.Cue, start, end float64) captions.Cue {
	cue.Start = max(start, start+cue.Start)
	cue.End = min(end, start+cue.End)
	for i := range cue.Words {
		cue.Words[i].Start += start
		cue.Words[i].End += start
	}
	return cue
}
