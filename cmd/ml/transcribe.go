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
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/text/language"
	"thirdcoast.systems/rewind/internal/contextwindow"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/deadzone"
	"thirdcoast.systems/rewind/internal/livedvr"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/internal/vision"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/ffmpeg"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/utils/format"
)

func handleTranscribe(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, downloadsDir string) (resultErr error) {
	q := dbc.Queries(ctx)
	video, err := q.GetVideoByID(ctx, job.VideoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("waiting_assets: video not found")
		}
		return fmt.Errorf("video: %w", err)
	}
	if video == nil {
		return fmt.Errorf("waiting_assets: video not found")
	}
	videoID := uuidString(video.ID)
	videoPath, cleanup := resolveVideoPath(ctx, video, downloadsDir)
	if cleanup != nil {
		defer cleanup()
	}
	if videoPath == "" {
		return fmt.Errorf("waiting_assets: no video file for %s", videoID)
	}
	if !video.IngestOpen {
		// Range repairs and ordinary Whisper runs both publish source timings.
		defer func() {
			if resultErr == nil {
				if err := transcription.QueueMissingWordTimes(ctx, q, video.ID); err != nil {
					resultErr = fmt.Errorf("queue missing word times: %w", err)
				}
			}
		}()
	}
	if job.RepairTranscript {
		return handleTranscriptRepair(ctx, dbc, job, videoPath)
	}
	// A full-file pass has no finished length while the download is open.
	// Requeue without a failure. Do not copy playable_through into duration_seconds.
	// The ranged window still runs; it is not rejected for covering only part of the file.
	if err := openDownloadWaitErr(video, job.RangeStart != nil && job.RangeEnd != nil); err != nil {
		return err
	}
	// Promoting every sibling flattens priority across live audio and historic
	// backfill. Let the ranged schedulers choose their own priorities.
	if !video.IngestOpen && job.Priority < plugin.PriorityBackground {
		if e := dbc.Queries(ctx).PromoteArchivedVideoJobs(ctx, &db.PromoteArchivedVideoJobsParams{
			VideoID:  video.ID,
			Priority: job.Priority,
		}); e != nil {
			slog.Warn("promote speaker and sound jobs", "video_id", videoID, "error", e)
		}
	}
	dir := filepath.Dir(videoPath)
	duration := 0.0
	if !video.IngestOpen && video.DurationSeconds != nil && *video.DurationSeconds > 0 {
		duration = float64(*video.DurationSeconds)
	} else if allowDurationRepair(video) {
		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		probed, probeErr := ffmpeg.ProbeDuration(probeCtx, videoPath)
		cancel()
		if probeErr == nil && probed > 0 && probed < math.MaxInt32 {
			seconds := int32(math.Ceil(probed))
			_ = q.RepairVideoDuration(ctx, &db.RepairVideoDurationParams{ID: video.ID, DurationSeconds: &seconds})
			duration = float64(seconds)
		}
	}
	var bounds []float64
	skipWhisper := false
	doneAtStart := false
	needScratch := isHTTPURL(videoPath)
	replaceTranscript := job.PromptVersion == transcription.ReplacePromptVersion
	if !replaceTranscript && job.RangeStart == nil && job.RangeEnd == nil {
		done, doneErr := transcriptCoversFile(ctx, q, video.ID, duration)
		if doneErr != nil {
			return doneErr
		}
		if done {
			allows, allowErr := transcriptAllowsSuccess(ctx, q, video.ID, duration)
			if allowErr != nil {
				return allowErr
			}
			// Saved captions only count when transcribed seconds cover the file.
			// A short prefix must keep slicing instead of succeeding.
			if allows {
				skipWhisper = true
				doneAtStart = true
				slog.Info("transcribe left saved captions", "video_id", videoID, "job_id", uuidString(job.ID))
			}
		}
	}
	var zones [][2]float64
	hasSkip := false
	if !skipWhisper {
		var zoneErr error
		zones, zoneErr = deadzone.Pairs(ctx, q, video.ID)
		if zoneErr != nil {
			return zoneErr
		}
		hasSkip = len(zones) > 0
	}
	if !skipWhisper && job.RangeStart != nil && job.RangeEnd != nil {
		start, end := *job.RangeStart, *job.RangeEnd
		bounds = []float64{start, end}
		if hasSkip {
			keptStart, keptEnd, ok := deadzone.ClipSpan(start, end, spansFromPairs(zones))
			if !ok {
				if err := coverSkippedCaptionRange(ctx, dbc, job, video.ID, start, end, replaceTranscript); err != nil {
					return err
				}
				skipWhisper = true
			} else {
				bounds = []float64{keptStart, keptEnd}
				needScratch = true
			}
		} else {
			needScratch = true
		}
	} else if !skipWhisper && (duration > 2*60 || hasSkip) {
		device := effectiveWhisperDevice(ctx, job.PromptVersion)
		var err error
		plan, err := loadCaptionPlan(ctx, q, video.ID, duration, captionSliceSeconds(ctx, device), replaceTranscript)
		if err != nil {
			return err
		}
		if !replaceTranscript {
			plan = keepExplicitCaptionRerun(plan, job)
		}
		plan, err = avoidDeadzones(ctx, q, video.ID, duration, captionSliceSeconds(ctx, device), replaceTranscript, plan)
		if err != nil {
			return err
		}
		switch plan.Mode {
		case transcription.CaptionDone:
			if replaceTranscript {
				skipWhisper = true
				doneAtStart = true
				break
			}
			finished, finErr := transcriptCoversFile(ctx, q, video.ID, duration)
			if finErr != nil {
				return finErr
			}
			if !finished {
				if err := rejectLowCoverage(ctx, q, video.ID, duration, videoID, job); err != nil {
					return err
				}
				slog.Warn("transcribe left short coverage", "video_id", videoID, "job_id", uuidString(job.ID))
				return errThinTranscript
			}
			skipWhisper = true
		case transcription.CaptionSlice:
			if err := transcribeCaptionSlices(ctx, dbc, job, video.ID, videoID, videoPath, duration, device); err != nil {
				return err
			}
			skipWhisper = true
		}
	}
	var capPath, lang string
	stats := &whisperRunStats{}
	if !skipWhisper {
		if needScratch {
			var err error
			dir, err = os.MkdirTemp("", "rewind-asr-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(dir) // Only this newly allocated scratch directory.
		}
		cfg := loadWhisperConfig(ctx)
		cfg.Stats = stats
		cfg.Device = effectiveWhisperDevice(ctx, job.PromptVersion)
		extract := bounds
		var wErr error
		capPath, lang, wErr = generateCaptionsWithWhisperConfig(ctx, videoPath, videoID, dir, cfg, extract...)
		if errors.Is(wErr, errAudioEnded) && len(bounds) == 2 {
			if err := coverMissingAudio(ctx, dbc, job, video.ID, videoPath, duration, bounds[0], bounds[1]); err != nil {
				return err
			}
		} else if wErr != nil {
			return wErr
		} else {
			q, tx, err := dbc.NewWithTX(ctx)
			if err != nil {
				return err
			}
			defer tx.Rollback(ctx)
			if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
				return leaseLost(err)
			}
			if err := guardArchiveCaptionWrite(ctx, q, job, lang); err != nil {
				return err
			}
			if len(bounds) == 2 {
				doc, err := readCaptionOutput(capPath, filepath.Join(dir, videoID+".captions."+lang+".vtt"))
				if err != nil {
					return err
				}
				if len(doc.Cues) == 0 {
					if err := storeSilentCaptionSpan(ctx, q, video.ID, lang, bounds[0], bounds[1], replaceTranscript); err != nil {
						return err
					}
				} else if err := transcription.StoreRange(ctx, q, video.ID, lang, doc.Cues, bounds[0], bounds[1]); err != nil {
					return err
				}
			} else if err := finishFullCaptionPass(ctx, q, video.ID, lang, capPath, duration, replaceTranscript); err != nil {
				return err
			}
			slog.Info("transcribe ingested captions", "video_id", videoID, "lang", lang, "path", capPath, "range", len(bounds) == 2)
			if err = tx.Commit(ctx); err != nil {
				return err
			}
		}
	}
	if len(bounds) != 2 {
		if err := rejectLowCoverage(ctx, dbc.Queries(ctx), video.ID, duration, videoID, job); err != nil {
			return err
		}
		if !doneAtStart {
			if err := rejectThinTranscript(ctx, dbc.Queries(ctx), video.ID, duration); err != nil {
				slog.Warn("transcribe left short coverage", "video_id", videoID, "job_id", uuidString(job.ID))
				return err
			}
		}
	}
	openRange := len(bounds) == 2 && video.IngestOpen
	if openRange {
		if e := maybeEnqueueDiarize(ctx, dbc, video.ID); e != nil {
			slog.Warn("enqueue live speakers", "video_id", videoID, "error", e)
		}
		if e := contextwindow.EnqueuePrefix(ctx, dbc, video.ID); e != nil {
			slog.Warn("enqueue prefix context", "video_id", videoID, "error", e)
		}
		// Whole-recording sound and tone analysis wait for a stable archive.
		return nil
	}
	if len(bounds) != 2 || (duration > 0 && bounds[1] >= duration-1) {
		if e := enqueueEnrichedContext(ctx, dbc.Queries(ctx), video.ID); e != nil {
			slog.Warn("enqueue context", "video_id", videoID, "error", e)
		}
	}
	if e := maybeEnqueueDiarize(ctx, dbc, video.ID); e != nil {
		slog.Warn("enqueue diarize", "video_id", videoID, "error", e)
	}
	if e := maybeEnqueueAudioEvents(ctx, dbc, video.ID); e != nil {
		slog.Warn("enqueue audio events", "video_id", videoID, "error", e)
	}
	if e := enqueueSpeechToneForVideo(ctx, dbc, video.ID); e != nil {
		slog.Warn("enqueue speech tone", "video_id", videoID, "error", e)
	}
	if job.Priority < plugin.PriorityBackground {
		promoteOpenVideo(ctx, dbc.Queries(ctx), video.ID, job.Priority)
	} else if promoteFollowOn(ctx, dbc, video.ID, job.Priority) {
		if e := dbc.Queries(ctx).PromoteArchivedVideoJobs(ctx, &db.PromoteArchivedVideoJobsParams{
			VideoID:  video.ID,
			Priority: plugin.PriorityFresh,
		}); e != nil {
			slog.Warn("promote fresh follow-on jobs", "video_id", videoID, "error", e)
		}
	}
	return nil
}

func effectiveCaptionDevice(promptVersion, whisperDevice, ingestDevice string) string {
	return transcription.EffectiveDevice(promptVersion, whisperDevice, ingestDevice)
}

// promoteFollowOn reports whether jobs queued after this transcribe belong at
// the front of the queue. A file archived in the last day qualifies even when
// this claim started at the sweep priority.
func promoteFollowOn(ctx context.Context, dbc *db.DatabaseConnection, videoID pgtype.UUID, jobPriority int32) bool {
	if jobPriority == plugin.PriorityFresh {
		return true
	}
	fresh, err := dbc.Queries(ctx).VideoClaimsFreshQueue(ctx, videoID)
	return err == nil && shouldPromoteFollowOn(jobPriority, fresh)
}

func shouldPromoteFollowOn(jobPriority int32, claimsFresh bool) bool {
	return jobPriority == plugin.PriorityFresh || claimsFresh
}

// keepExplicitCaptionRerun lets the Captions button replace a finished long
// transcript. Every other pass leaves that transcript alone.
func keepExplicitCaptionRerun(plan transcription.CaptionPlan, job *db.MlJob) transcription.CaptionPlan {
	if plan.Mode != transcription.CaptionDone || job == nil || job.PromptVersion != transcription.ReplacePromptVersion {
		return plan
	}
	plan.Mode = transcription.CaptionFull
	return plan
}

func transcriptCoversFile(ctx context.Context, q *db.Queries, videoID pgtype.UUID, duration float64) (bool, error) {
	if q == nil || duration <= 0 {
		return false, nil
	}
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) || tr == nil {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if verifiedWhisperCoverage(tr, duration) {
		return true, nil
	}
	skip, err := deadzone.Pairs(ctx, q, videoID)
	if err != nil {
		return false, err
	}
	return transcriptResultDone(duration, tr.Coverage, tr.Text, tr.Cues, skip...), nil
}

// avoidDeadzones turns a full-file captions pass into slices when a skip range
// is stored, so the intro is not sent to speech recognition.
func avoidDeadzones(ctx context.Context, q *db.Queries, videoID pgtype.UUID, duration, slice float64, replace bool, plan transcription.CaptionPlan) (transcription.CaptionPlan, error) {
	if plan.Mode != transcription.CaptionFull || duration <= 0 {
		return plan, nil
	}
	zones, err := deadzone.Pairs(ctx, q, videoID)
	if err != nil || len(zones) == 0 {
		return plan, err
	}
	if !replace {
		tr, trErr := q.GetVideoTranscript(ctx, videoID)
		if trErr != nil && !errors.Is(trErr, pgx.ErrNoRows) {
			return transcription.CaptionPlan{}, trErr
		}
		// A finished transcript stores empty coverage. Slices cannot replace
		// it, and an empty coverage plan would start again at zero.
		if tr != nil && len(bytes.TrimSpace(tr.Coverage)) == 0 && captions.TranscriptHasSpeech(tr.Text, tr.Cues) {
			return plan, nil
		}
	}
	coverage, err := loadCaptionCoverage(ctx, q, videoID, duration, replace)
	if err != nil {
		return transcription.CaptionPlan{}, err
	}
	coverage = append(coverage, zones...)
	start, end, ok := transcription.NextSlice(coverage, duration, slice)
	if !ok {
		return transcription.CaptionPlan{Mode: transcription.CaptionDone}, nil
	}
	return transcription.CaptionPlan{Mode: transcription.CaptionSlice, Start: start, End: end, Yield: end < duration-1}, nil
}

// transcribeCompletionError fails a finished pass whose transcribed seconds
// cover under 90% of duration. Silence placeholders and unmeasurable rows pass.
func transcribeCompletionError(duration float64, coverage, cues []byte, text string) error {
	if transcription.AllowsSuccess(duration, coverage, cues, text) {
		return nil
	}
	return transcription.ErrCoverageLow
}

func transcriptAllowsSuccess(ctx context.Context, q *db.Queries, videoID pgtype.UUID, duration float64) (bool, error) {
	if q == nil {
		return true, nil
	}
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && tr == nil) {
		return transcribeCompletionError(duration, nil, nil, "") == nil, nil
	}
	if err != nil {
		return false, err
	}
	return transcribeCompletionError(duration, tr.Coverage, tr.Cues, tr.Text) == nil, nil
}

func rejectLowCoverage(ctx context.Context, q *db.Queries, videoID pgtype.UUID, duration float64, videoIDText string, job *db.MlJob) error {
	allows, err := transcriptAllowsSuccess(ctx, q, videoID, duration)
	if err != nil {
		return err
	}
	if allows {
		return nil
	}
	jobID := ""
	if job != nil {
		jobID = uuidString(job.ID)
	}
	slog.Warn("transcribe coverage_low", "video_id", videoIDText, "job_id", jobID)
	return transcription.ErrCoverageLow
}

func rejectThinTranscript(ctx context.Context, q *db.Queries, videoID pgtype.UUID, duration float64) error {
	if q == nil || duration <= 2*60 {
		return nil
	}
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && tr == nil {
		return errThinTranscript
	}
	if err != nil {
		return err
	}
	if verifiedWhisperCoverage(tr, duration) {
		return nil
	}
	skip, err := deadzone.Pairs(ctx, q, videoID)
	if err != nil {
		return err
	}
	if transcriptSpeechTooThin(duration, tr.Coverage, tr.Text, tr.Cues, skip...) {
		return errThinTranscript
	}
	return nil
}

// Verified Whisper slices record where audio was checked, including silent spans.
// The amount of speech is only a fallback for transcripts without that record.
func verifiedWhisperCoverage(tr *db.VideoTranscript, duration float64) bool {
	return tr.Source == transcription.SourceWhisper && coverageReachesEnd(tr.Coverage, duration)
}

type missingAudio int

const (
	missingAudioRetry missingAudio = iota
	missingAudioSlice
	missingAudioTail
)

// classifyMissingAudio decides what to do when a window decoded no samples.
// Packets in the window mean the bytes are there and the read should be tried
// again. No packets anywhere later means the file ends here. A later packet
// means this window is a gap and only that window is skipped.
func classifyMissingAudio(inSlice, atEnd bool) missingAudio {
	if inSlice {
		return missingAudioRetry
	}
	if atEnd {
		return missingAudioSlice
	}
	return missingAudioTail
}

func regionHasAudio(ctx context.Context, path string, start, end float64) (bool, error) {
	if end <= start {
		return false, nil
	}
	points := [][2]float64{{start, math.Min(end, start+5)}}
	if end-start > 10 {
		mid := (start + end) / 2
		points = append(points, [2]float64{math.Max(start, mid-2), math.Min(end, mid+2)})
		points = append(points, [2]float64{math.Max(start, end-5), end})
	}
	for _, point := range points {
		has, err := audioIndexedAt(ctx, path, point[0], point[1])
		if err != nil || has {
			return has, err
		}
	}
	return false, nil
}

var errIncompleteMaster = errors.New("archived media ends before its reported duration")

// coverMissingAudio records a verified gap in the audio track. A truncated
// master leaves the saved captions in place and waits for a complete source.
func coverMissingAudio(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, videoID pgtype.UUID, videoPath string, duration, start, end float64) error {
	if duration > 0 && end > duration {
		end = duration
	}
	if !(end > start) || (duration > 0 && start >= duration-0.5) {
		return nil
	}
	inSlice, err := regionHasAudio(ctx, videoPath, start, end)
	if err != nil {
		return err
	}
	atEnd := false
	if duration > end+1 {
		atEnd, err = audioIndexedAt(ctx, videoPath, math.Max(0, duration-5), duration)
		if err != nil {
			return err
		}
	}
	switch classifyMissingAudio(inSlice, atEnd) {
	case missingAudioRetry:
		return fmt.Errorf("whisper: audio at %.0fs did not decode (%w)", start, errAudioEnded)
	case missingAudioSlice:
		if err = storeMissingAudio(ctx, dbc, job, videoID, start, end, duration, false); err != nil {
			return err
		}
	default:
		if duration > start+30 {
			// V excludes still cover art. A video with picture at the start
			// and neither picture nor audio near its end is incomplete.
			hasVideo, err := streamIndexedAt(ctx, videoPath, "V:0", 0, 10)
			if err != nil {
				return err
			}
			if hasVideo {
				tailVideo, err := streamIndexedAt(ctx, videoPath, "V:0", duration-15, duration)
				if err != nil {
					return err
				}
				if !tailVideo {
					return fmt.Errorf("%w: no readable audio or video near %.0fs; restore the complete source", errIncompleteMaster, duration)
				}
			}
		}
		coverEnd := end
		tail := false
		if duration > end+0.5 {
			coverEnd = duration
			tail = true
		}
		if err = storeMissingAudio(ctx, dbc, job, videoID, start, coverEnd, duration, tail); err != nil {
			return err
		}
		end = coverEnd
	}
	slog.Warn("transcribe left audio that is not in the file", "video_id", uuidString(videoID), "start", start, "end", end, "duration", duration)
	return nil
}

func storeMissingAudio(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, videoID pgtype.UUID, start, end, duration float64, tail bool) error {
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if job != nil {
		if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
			return leaseLost(err)
		}
	}
	lang := "en"
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if tr != nil {
		if tag := language.Tag(tr.Lang).String(); tag != "" && tag != "und" {
			lang = tag
		}
	}
	if err := guardArchiveCaptionWrite(ctx, q, job, lang); err != nil {
		return err
	}
	replace := job != nil && job.PromptVersion == transcription.ReplacePromptVersion
	if err = storeSilentCaptionSpan(ctx, q, videoID, lang, start, end, replace); err != nil {
		return err
	}
	if tail && end > start+0.2 {
		// Start a hair later so a skip that already ends on this slice is not
		// widened back over audio that was decoded.
		if _, err = deadzone.Save(ctx, q, videoID, start+0.2, end, duration); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func transcribeCaptionSlices(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, videoID pgtype.UUID, videoIDText, videoPath string, duration float64, device string) error {
	return transcribeCaptionSlicesWithRunner(ctx, dbc, job, videoID, videoIDText, videoPath, duration, device,
		func(sliceCtx context.Context, plan transcription.CaptionPlan, outDir string, cfg whisperConfig, audioStart float64) (*captions.Document, string, error) {
			capPath, lang, err := generateCaptionsWithWhisperConfig(sliceCtx, videoPath, videoIDText, outDir, cfg, audioStart, plan.End)
			if err != nil {
				return nil, "", err
			}
			doc, err := readCaptionOutput(capPath, filepath.Join(outDir, videoIDText+".captions."+lang+".vtt"))
			return doc, lang, err
		})
}

type captionSliceRunner func(context.Context, transcription.CaptionPlan, string, whisperConfig, float64) (*captions.Document, string, error)

func transcribeCaptionSlicesWithRunner(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, videoID pgtype.UUID, videoIDText, videoPath string, duration float64, device string, run captionSliceRunner) error {
	sliceSeconds := captionSliceSeconds(ctx, device)
	if sliceSeconds <= 0 {
		return fmt.Errorf("invalid caption slice length %.2f", sliceSeconds)
	}
	baseConfig := loadWhisperConfig(ctx)
	baseConfig.Device = device
	progressMu := sync.Mutex{}
	lastPlanned := -1.0
	stuck := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		limit := captionSliceConcurrency(device, whisperPool.readyCount())
		q := dbc.Queries(ctx)
		replaceCoverage := job != nil && job.PromptVersion == transcription.ReplacePromptVersion
		coverage, err := loadCaptionCoverage(ctx, q, videoID, duration, replaceCoverage)
		if err != nil {
			return err
		}
		head := transcription.PlanCaptionBatch(coverage, duration, sliceSeconds, 1)
		if len(head) == 0 {
			return nil
		}
		// A slice that does not extend coverage would plan the same start forever.
		if head[0].Start == lastPlanned {
			stuck++
			if stuck >= 2 {
				return errThinTranscript
			}
		} else {
			stuck = 0
		}
		lastPlanned = head[0].Start
		kind, id, yield, err := gpuJobShouldYield(ctx, dbc.Queries(ctx), job.Kind, job.Priority)
		if err != nil {
			return err
		}
		if yield {
			if err := bumpMLJobYields(ctx, dbc.Queries(ctx), job); err != nil {
				return err
			}
			return peerYield(kind, id, yieldBackoff(job.Checkpoint))
		}
		plans := transcription.PlanCaptionBatch(coverage, duration, sliceSeconds, limit)
		err = runCaptionBatch(ctx, plans, limit, func(sliceCtx context.Context, slice transcription.CaptionPlan) error {
			if err := sliceCtx.Err(); err != nil {
				return err
			}
			audioStart := slice.Start - transcription.LeadIn(slice.Start)
			if audioStart < 0 {
				audioStart = 0
			}
			outDir, err := os.MkdirTemp("", "rewind-asr-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(outDir)
			cfg := baseConfig
			stats := &whisperRunStats{}
			cfg.Stats = stats
			cfg.Timeout = sliceWhisperTimeout(slice.End-slice.Start, cfg.Timeout)
			if slice.Start > 0 {
				cfg.Prompt = slicePrompt(sliceCtx, dbc.Queries(sliceCtx), videoID, slice.Start)
			}
			doc, lang, err := run(sliceCtx, slice, outDir, cfg, audioStart)
			if errors.Is(err, errAudioEnded) {
				return coverMissingAudio(sliceCtx, dbc, job, videoID, videoPath, duration, slice.Start, slice.End)
			}
			if err != nil {
				return err
			}
			cues := transcription.SpanCues(doc.Cues, audioStart, slice.Start, slice.End)
			cues = retrySliceGaps(sliceCtx, cues, slice, outDir, cfg, lang, run)
			if err := sliceCtx.Err(); err != nil {
				return err
			}
			txQ, tx, err := dbc.NewWithTX(sliceCtx)
			if err != nil {
				return err
			}
			defer tx.Rollback(sliceCtx)
			if _, err := txQ.LockMLPublication(sliceCtx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
				return leaseLost(err)
			}
			if err := guardArchiveCaptionWrite(sliceCtx, txQ, job, lang); err != nil {
				return err
			}
			store := transcription.StoreSlice
			if job != nil && job.PromptVersion == transcription.ReplacePromptVersion {
				store = transcription.StoreReplacingSlice
			}
			if err := store(sliceCtx, txQ, videoID, lang, cues, slice.Start, slice.End); err != nil {
				return err
			}
			coverage, err := loadCaptionCoverage(sliceCtx, txQ, videoID, duration, job != nil && job.PromptVersion == transcription.ReplacePromptVersion)
			if err != nil {
				return err
			}
			covered, slicesDone, slicesTotal, percent := transcription.CoverageProgress(coverage, duration, sliceSeconds)
			progressMu.Lock()
			checkpoint, err := reportCaptionSlice(sliceCtx, txQ, job, slice, duration, stats.Device, stats.RTF, covered, slicesDone, slicesTotal, percent)
			if err != nil {
				progressMu.Unlock()
				return err
			}
			if err := tx.Commit(sliceCtx); err != nil {
				progressMu.Unlock()
				return err
			}
			job.Checkpoint = checkpoint
			progressMu.Unlock()
			slog.Info("transcribe ingested captions", "video_id", videoIDText, "lang", lang, "slice_start", slice.Start, "slice_end", slice.End, "device", stats.Device, "rtf", stats.RTF)
			return nil
		})
		if err != nil {
			return err
		}
	}
}

func captionSliceConcurrency(device string, ready int) int {
	if !whisperGPUDevice(device) {
		return 1
	}
	if ready < 1 {
		return 1
	}
	return ready
}

func readCaptionOutput(path, vttPath string) (*captions.Document, error) {
	if !strings.EqualFold(filepath.Ext(path), ".json") {
		return captions.CleanFile(path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cues, err := captions.ParseWhisperJSON(raw)
	if err != nil {
		logWhisperParseFailure(raw, err)
		return nil, err
	}
	if len(cues) == 0 {
		return &captions.Document{}, nil
	}
	var vtt bytes.Buffer
	if err := captions.WriteVTT(&vtt, cues); err != nil {
		return nil, err
	}
	if err := os.WriteFile(vttPath, vtt.Bytes(), 0o644); err != nil {
		return nil, err
	}
	return &captions.Document{Cues: cues}, nil
}

func finishFullCaptionPass(ctx context.Context, q *db.Queries, videoID pgtype.UUID, lang, path string, duration float64, replace bool) error {
	if strings.EqualFold(filepath.Ext(path), ".json") {
		doc, err := readCaptionOutput(path, strings.TrimSuffix(path, filepath.Ext(path))+".vtt")
		if err != nil {
			return err
		}
		if len(doc.Cues) == 0 {
			if !(duration > 0) {
				return fmt.Errorf("silent captions have no positive duration")
			}
			return storeSilentCaptionSpan(ctx, q, videoID, lang, 0, duration, replace)
		}
	}
	if err := ingestTranscriptFile(ctx, q, videoID, lang, path, replace); err != nil {
		return fmt.Errorf("ingest transcript: %w", err)
	}
	return nil
}

// coverSkippedCaptionRange records a requested caption span as covered when the
// whole span sits inside a skip range, so speech recognition is not run there.
func coverSkippedCaptionRange(ctx context.Context, dbc *db.DatabaseConnection, job *db.MlJob, videoID pgtype.UUID, start, end float64, replace bool) error {
	q, tx, err := dbc.NewWithTX(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if job != nil {
		if _, err = q.LockMLPublication(ctx, &db.LockMLPublicationParams{ID: job.ID, LeaseToken: job.LeaseToken}); err != nil {
			return leaseLost(err)
		}
	}
	if err := guardArchiveCaptionWrite(ctx, q, job, ""); err != nil {
		return err
	}
	lang := "en"
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if tr != nil {
		if tag := language.Tag(tr.Lang).String(); tag != "" && tag != "und" {
			lang = tag
		}
	}
	if err = storeSilentCaptionSpan(ctx, q, videoID, lang, start, end, replace); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func spansFromPairs(pairs [][2]float64) []deadzone.Span {
	out := make([]deadzone.Span, 0, len(pairs))
	for _, pair := range pairs {
		if pair[1] > pair[0] {
			out = append(out, deadzone.Span{Start: pair[0], End: pair[1]})
		}
	}
	return out
}

func storeSilentCaptionSpan(ctx context.Context, q *db.Queries, videoID pgtype.UUID, lang string, start, end float64, replace bool) error {
	if !(end > start) {
		return fmt.Errorf("silent captions have no positive range")
	}
	store := transcription.StoreSlice
	if replace {
		store = transcription.StoreReplacingSlice
	}
	return store(ctx, q, videoID, lang, nil, start, end)
}

func logWhisperParseFailure(raw []byte, err error) {
	slog.Warn("parse whisper JSON", "error", err, "bytes", whisperLogPreview(raw, 512), "keys", whisperTopLevelKeys(raw))
}

func whisperTopLevelKeys(raw []byte) []string {
	var shape map[string]json.RawMessage
	if json.Unmarshal(raw, &shape) != nil {
		return nil
	}
	keys := make([]string, 0, len(shape))
	for key := range shape {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func whisperLogPreview(raw []byte, limit int) string {
	if limit <= 0 {
		limit = 512
	}
	s := string(raw)
	if len(s) > limit {
		s = strings.ToValidUTF8(s[:limit], "")
	}
	s = redactWhisperPreview(s)
	if len(s) > limit {
		s = strings.ToValidUTF8(s[:limit], "")
	}
	return s
}

func redactWhisperPreview(s string) string {
	lower := strings.ToLower(s)
	keys := []string{
		"access_token", "refresh_token", "file_path", "filepath", "filename",
		"api_key", "apikey", "authorization", "password", "secret",
		"tokens", "token", "path", "file",
	}
	cut := len(s)
	for _, key := range keys {
		if i := strings.Index(lower, `"`+key+`"`); i >= 0 && i < cut {
			cut = i
		}
	}
	if cut < len(s) {
		return s[:cut] + `"[redacted]"`
	}
	return s
}

func loadCaptionCoverage(ctx context.Context, q *db.Queries, videoID pgtype.UUID, duration float64, replace bool) ([][2]float64, error) {
	if q == nil {
		return nil, nil
	}
	if replace {
		tr, err := q.GetVideoTranscript(ctx, videoID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && tr == nil) {
			return coverSkipped(ctx, q, videoID, nil)
		}
		if err != nil {
			return nil, err
		}
		raw := transcription.ReplacementCoverage(tr.Source, tr.Coverage, tr.Cues)
		if len(raw) == 0 {
			return coverSkipped(ctx, q, videoID, nil)
		}
		var coverage [][2]float64
		if err := json.Unmarshal(raw, &coverage); err != nil {
			return nil, fmt.Errorf("transcript coverage: %w", err)
		}
		return coverSkipped(ctx, q, videoID, coverage)
	}
	raw, err := q.GetTranscriptCoverage(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return coverSkipped(ctx, q, videoID, nil)
	}
	if err != nil {
		return nil, err
	}
	planned := raw
	if tr, transcriptErr := q.GetVideoTranscript(ctx, videoID); transcriptErr == nil && tr != nil {
		_, planned = captionPlanArgs(raw, tr.Text, tr.Cues, duration)
		if captionCoverageFinished(planned, tr) {
			return nil, nil
		}
	} else if transcriptErr != nil && !errors.Is(transcriptErr, pgx.ErrNoRows) {
		return nil, transcriptErr
	}
	return coverageWithSkip(ctx, q, videoID, planned)
}

func captionCoverageFinished(planned []byte, tr *db.VideoTranscript) bool {
	if tr == nil {
		return false
	}
	trimmed := bytes.TrimSpace(planned)
	if len(trimmed) != 0 && string(trimmed) != "null" && string(trimmed) != "[]" {
		return false
	}
	return captions.TranscriptHasSpeech(tr.Text, tr.Cues)
}

func coverageWithSkip(ctx context.Context, q *db.Queries, videoID pgtype.UUID, raw []byte) ([][2]float64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" || string(trimmed) == "[]" {
		return coverSkipped(ctx, q, videoID, nil)
	}
	var coverage [][2]float64
	if err := json.Unmarshal(trimmed, &coverage); err != nil {
		return nil, fmt.Errorf("transcript coverage: %w", err)
	}
	return coverSkipped(ctx, q, videoID, coverage)
}

func coverSkipped(ctx context.Context, q *db.Queries, videoID pgtype.UUID, coverage [][2]float64) ([][2]float64, error) {
	zones, err := deadzone.Pairs(ctx, q, videoID)
	if err != nil {
		return nil, err
	}
	if len(zones) == 0 {
		return coverage, nil
	}
	return append(coverage, zones...), nil
}

func forcedCaptionPlan(duration, sliceSeconds float64, tr *db.VideoTranscript) (transcription.CaptionPlan, error) {
	var coverage []byte
	if tr != nil {
		coverage = transcription.ReplacementCoverage(tr.Source, tr.Coverage, tr.Cues)
	}
	return transcription.ReplaceCaptionPlan(duration, sliceSeconds, coverage)
}

func loadCaptionPlan(ctx context.Context, q *db.Queries, videoID pgtype.UUID, duration, sliceSeconds float64, replace bool) (transcription.CaptionPlan, error) {
	if replace {
		tr, err := q.GetVideoTranscript(ctx, videoID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && tr == nil) {
			return transcription.ReplaceCaptionPlan(duration, sliceSeconds, nil)
		}
		if err != nil {
			return transcription.CaptionPlan{}, err
		}
		return transcription.ReplaceCaptionPlan(duration, sliceSeconds, transcription.ReplacementCoverage(tr.Source, tr.Coverage, tr.Cues))
	}
	skip, err := deadzone.Pairs(ctx, q, videoID)
	if err != nil {
		return transcription.CaptionPlan{}, err
	}
	coverage, err := q.GetTranscriptCoverage(ctx, videoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return transcription.PlanCaptionWorkSlice(false, nil, duration, sliceSeconds)
	}
	if err != nil {
		return transcription.CaptionPlan{}, err
	}
	if tr, terr := q.GetVideoTranscript(ctx, videoID); terr == nil && tr != nil {
		hasRow, cov := captionPlanArgs(coverage, tr.Text, tr.Cues, duration)
		if forceThinCaptionSlices(duration, cov, tr.Text, tr.Cues, skip...) {
			return planThinCaptionWork(cov, duration, sliceSeconds, tr.Cues)
		}
		return transcription.PlanCaptionWorkSlice(hasRow, cov, duration, sliceSeconds)
	}
	if forceThinCaptionSlices(duration, coverage, "", nil, skip...) {
		return planThinCaptionWork(coverage, duration, sliceSeconds, nil)
	}
	return transcription.PlanCaptionWorkSlice(true, coverage, duration, sliceSeconds)
}

// minStoredSpeechCoverage is the share of a video longer than two minutes that stored speech must cover before the transcript job can succeed.
const minStoredSpeechCoverage = 0.5

var errThinTranscript = errors.New("transcript speech coverage is below minimum")

// captionPlanArgs keeps stored coverage when the text is only silence.
// A row with empty coverage and no speech is a placeholder such as
// "[no audio]", not a finished transcript, so the next plan starts over.
// A silent window that already extended coverage is progress. Discarding
// it makes the worker repeat that window. Empty coverage whose cues end
// well before a long file is a partial transcript that was stored as
// complete; the next plan continues after the last cue. Thin speech on a
// video longer than two minutes stays partial even when that cue is near the end.
// Non-empty coverage is returned unchanged so a short prefix is not dropped.
func captionPlanArgs(coverage []byte, text string, cues []byte, duration float64) (hasRow bool, cov []byte) {
	if len(coverage) == 0 && !captions.TranscriptHasSpeech(text, cues) {
		return false, nil
	}
	if len(coverage) == 0 && duration > 2*60 && captions.TranscriptHasSpeech(text, cues) {
		if end, ok := coveredCueEnd(cues); ok && end+0.5 < duration {
			far := end+transcription.EndSlackSeconds < duration
			frac, fracOK := speechCueFraction(cues, duration)
			if far || (fracOK && frac < minStoredSpeechCoverage) {
				raw, err := json.Marshal([][2]float64{{0, end}})
				if err == nil {
					return true, raw
				}
			}
		}
	}
	return true, coverage
}

// transcriptResultDone is whether this stored transcript may finish the job.
// A silence placeholder is done. Speech below minStoredSpeechCoverage on a
// video longer than two minutes is not, including when the coverage JSON is only a short prefix.
func transcriptResultDone(duration float64, coverage []byte, text string, cues []byte, skip ...[2]float64) bool {
	if silencePlaceholderDone(duration, coverage, text, cues) {
		return true
	}
	if transcriptSpeechTooThin(duration, coverage, text, cues, skip...) {
		return false
	}
	if !captions.TranscriptHasSpeech(text, cues) {
		return coverageReachesEnd(coverage, duration)
	}
	return transcription.TranscriptFinished(duration, coverage, cues)
}

func transcriptSpeechTooThin(duration float64, coverage []byte, text string, cues []byte, skip ...[2]float64) bool {
	if duration <= 2*60 || !captions.TranscriptHasSpeech(text, cues) {
		return false
	}
	return storedSpeechFraction(duration, coverage, cues, skip...) < minStoredSpeechCoverage
}

func forceThinCaptionSlices(duration float64, coverage []byte, text string, cues []byte, skip ...[2]float64) bool {
	if duration <= 2*60 {
		return false
	}
	return !transcriptResultDone(duration, coverage, text, cues, skip...)
}

// planThinCaptionWork plans the next uncovered slice. It does not treat a short prefix as finished
// and it does not rewrite the stored coverage.
func planThinCaptionWork(coverage []byte, duration, sliceSeconds float64, cues []byte) (transcription.CaptionPlan, error) {
	ranges, err := coverageRanges(coverage)
	if err != nil {
		return transcription.CaptionPlan{}, err
	}
	if len(ranges) == 0 {
		if end, ok := coveredCueEnd(cues); ok && end+0.5 < duration {
			ranges = [][2]float64{{0, end}}
		}
	}
	start, end, ok := transcription.NextSlice(ranges, duration, sliceSeconds)
	if !ok {
		return transcription.CaptionPlan{Mode: transcription.CaptionDone}, nil
	}
	return transcription.CaptionPlan{Mode: transcription.CaptionSlice, Start: start, End: end, Yield: end < duration-1}, nil
}

func silencePlaceholderDone(duration float64, coverage []byte, text string, cues []byte) bool {
	if !isSilencePlaceholder(text, cues) {
		return false
	}
	ranges, err := coverageRanges(coverage)
	if err != nil {
		return false
	}
	return len(ranges) == 0 || coverageReachesEnd(coverage, duration)
}

func isSilencePlaceholder(text string, cues []byte) bool {
	if captions.IsSilencePlaceholder(text) {
		return true
	}
	parsed, ok := parseStoredCues(cues)
	return ok && captions.SilenceOnly(parsed)
}

func coverageReachesEnd(coverage []byte, duration float64) bool {
	if duration <= 0 {
		return false
	}
	ranges, err := coverageRanges(coverage)
	if err != nil || len(ranges) == 0 {
		return false
	}
	return transcription.ContiguousCovered(ranges, duration) >= duration-1
}

func storedSpeechFraction(duration float64, coverage, cues []byte, skip ...[2]float64) float64 {
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return 0
	}
	if len(skip) > 0 {
		zones := make([]deadzone.Span, len(skip))
		for i, span := range skip {
			zones[i] = deadzone.Span{Start: span[0], End: span[1]}
		}
		kept := duration - deadzone.CoveredSeconds(zones, duration)
		if kept < 1 {
			return 1
		}
		speech, speechOK := speechOutsideSeconds(cues, zones, duration)
		cov, covOK := coverageFraction(coverage, duration)
		if speechOK {
			frac := speech / kept
			if covOK && cov < frac {
				return cov
			}
			return frac
		}
		if covOK {
			return cov
		}
		return 0
	}
	cue, cueOK := speechCueFraction(cues, duration)
	cov, covOK := coverageFraction(coverage, duration)
	switch {
	case cueOK && covOK:
		if cue < cov {
			return cue
		}
		return cov
	case cueOK:
		return cue
	case covOK:
		return cov
	default:
		return 0
	}
}

func speechOutsideSeconds(cues []byte, zones []deadzone.Span, duration float64) (float64, bool) {
	parsed, ok := parseStoredCues(cues)
	if !ok {
		return 0, false
	}
	spans := make([][2]float64, 0, len(parsed))
	for _, cue := range parsed {
		if captions.IsSilencePlaceholder(cue.Text) {
			continue
		}
		start, end, clipped := deadzone.ClipSpan(cue.Start, cue.End, zones)
		if clipped {
			spans = append(spans, [2]float64{start, end})
		}
	}
	if len(spans) == 0 {
		return 0, false
	}
	return unionSeconds(spans, duration), true
}

func speechCueFraction(cues []byte, duration float64) (float64, bool) {
	parsed, ok := parseStoredCues(cues)
	if !ok {
		return 0, false
	}
	spans := make([][2]float64, 0, len(parsed))
	for _, cue := range parsed {
		if captions.IsSilencePlaceholder(cue.Text) {
			continue
		}
		if cue.End > cue.Start {
			spans = append(spans, [2]float64{cue.Start, cue.End})
		}
	}
	if len(spans) == 0 {
		return 0, false
	}
	return unionSeconds(spans, duration) / duration, true
}

func coverageFraction(coverage []byte, duration float64) (float64, bool) {
	ranges, err := coverageRanges(coverage)
	if err != nil || len(ranges) == 0 {
		return 0, false
	}
	return unionSeconds(ranges, duration) / duration, true
}

func coverageRanges(coverage []byte) ([][2]float64, error) {
	trimmed := bytes.TrimSpace(coverage)
	if len(trimmed) == 0 || string(trimmed) == "null" || string(trimmed) == "[]" {
		return nil, nil
	}
	var ranges [][2]float64
	if err := json.Unmarshal(trimmed, &ranges); err != nil {
		return nil, fmt.Errorf("transcript coverage: %w", err)
	}
	return ranges, nil
}

func parseStoredCues(cues []byte) ([]captions.Cue, bool) {
	trimmed := bytes.TrimSpace(cues)
	if len(trimmed) == 0 || string(trimmed) == "null" || string(trimmed) == "[]" {
		return nil, false
	}
	var parsed []captions.Cue
	if err := json.Unmarshal(trimmed, &parsed); err != nil || len(parsed) == 0 {
		return nil, false
	}
	return parsed, true
}

func unionSeconds(spans [][2]float64, duration float64) float64 {
	if duration <= 0 || len(spans) == 0 {
		return 0
	}
	sorted := append([][2]float64(nil), spans...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i][0] < sorted[j][0] })
	total := 0.0
	start, end := -1.0, -1.0
	for _, span := range sorted {
		s, e := span[0], span[1]
		if e < s {
			continue
		}
		if s < 0 {
			s = 0
		}
		if e > duration {
			e = duration
		}
		if e <= s {
			continue
		}
		if start < 0 {
			start, end = s, e
			continue
		}
		if s <= end {
			if e > end {
				end = e
			}
			continue
		}
		total += end - start
		start, end = s, e
	}
	if start >= 0 {
		total += end - start
	}
	if total < 0 {
		return 0
	}
	if total > duration {
		return duration
	}
	return total
}

func coveredCueEnd(cuesJSON []byte) (float64, bool) {
	if len(cuesJSON) == 0 || string(cuesJSON) == "null" {
		return 0, false
	}
	var cues []captions.Cue
	if err := json.Unmarshal(cuesJSON, &cues); err != nil || len(cues) == 0 {
		return 0, false
	}
	end := 0.0
	for _, c := range cues {
		if c.End > end {
			end = c.End
		}
	}
	return end, end > 0
}

// sliceWhisperTimeout is three times the slice, and at least one minute.
// A positive configured timeout that is shorter is kept.
func sliceWhisperTimeout(sliceSeconds float64, configured time.Duration) time.Duration {
	const floor = 60 * time.Second
	limit := floor
	if sliceSeconds > 0 {
		if scaled := time.Duration(sliceSeconds * 3 * float64(time.Second)); scaled > limit {
			limit = scaled
		}
	}
	if configured > 0 && configured < limit {
		return configured
	}
	return limit
}

// slicePrompt is the previous span's closing words. A missing transcript row
// or a row with no cue ending by spanStart leaves the prompt empty.
func slicePrompt(ctx context.Context, q *db.Queries, videoID pgtype.UUID, spanStart float64) string {
	tr, err := q.GetVideoTranscript(ctx, videoID)
	if err != nil || tr == nil || len(tr.Cues) == 0 {
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("caption slice prompt", "error", err)
		}
		return ""
	}
	var cues []captions.Cue
	if err := json.Unmarshal(tr.Cues, &cues); err != nil {
		slog.Warn("caption slice prompt", "error", err)
		return ""
	}
	return transcription.PromptTail(cues, spanStart)
}

func reportCaptionSlice(ctx context.Context, q *db.Queries, job *db.MlJob, plan transcription.CaptionPlan, duration float64, device string, rtf, covered float64, slicesDone, slicesTotal int, percent float64) ([]byte, error) {
	msg := fmt.Sprintf("Captions %s–%s of %s", format.Duration(plan.Start), format.Duration(plan.End), format.Duration(duration))
	obj := map[string]any{}
	if job != nil && len(job.Checkpoint) > 0 {
		_ = json.Unmarshal(job.Checkpoint, &obj)
	}
	if obj == nil {
		obj = map[string]any{}
	}
	obj["message"] = msg
	obj["slice_start"] = plan.Start
	obj["slice_end"] = plan.End
	obj["covered_seconds"] = covered
	obj["slices_done"] = slicesDone
	obj["slices_total"] = slicesTotal
	obj["percent"] = math.Min(100, percent)
	if percent >= 100 {
		obj["failure_count"] = 0
	} else {
		obj["failure_count"] = job.FailureCount
	}
	if device != "" {
		obj["device"] = device
		obj["rtf"] = rtf
	} else {
		delete(obj, "device")
		delete(obj, "rtf")
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	n, err := q.UpdateMLJobProgress(ctx, &db.UpdateMLJobProgressParams{ID: job.ID, LeaseToken: job.LeaseToken, Checkpoint: raw})
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, leaseLost(pgx.ErrNoRows)
	}
	return raw, nil
}

var videoExts = []string{".mp4", ".webm", ".mkv", ".mov", ".avi"}

// openDownloadFullPass is the full-file transcribe while ingest is still open.
// A ranged window is not a full pass and is not turned away.
func openDownloadFullPass(video *db.Video, ranged bool) bool {
	return video != nil && video.IngestOpen && !ranged
}

// openDownloadWaitErr requeues a full-file pass without counting a failure.
// vision.ErrYield is the worker's no-failure requeue. A ranged window returns nil.
func openDownloadWaitErr(video *db.Video, ranged bool) error {
	if openDownloadFullPass(video, ranged) {
		return vision.ErrYield
	}
	return nil
}

// allowDurationRepair is false while a download is open. duration_seconds
// stays empty until close. playable_through is not written into it.
func allowDurationRepair(video *db.Video) bool {
	if video == nil || video.IngestOpen {
		return false
	}
	return video.DurationSeconds == nil || *video.DurationSeconds <= 0
}

// mediaProbeOK reports whether ffprobe can read a path. A .ts master is
// accepted only when video_path already names it and this returns true.
var mediaProbeOK = func(ctx context.Context, path string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := ffmpeg.Probe(probeCtx, path)
	return err == nil
}

func spoolPartPath(path string) bool {
	return strings.HasSuffix(strings.ToLower(filepath.Base(strings.TrimSpace(path))), ".part")
}

func tsMasterPath(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".ts", ".mts", ".m2ts":
		return true
	default:
		return false
	}
}

func isHTTPURL(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://")
}

// resolveVideoPath order: videos.video_path → plugin.LocalMaster → downloadsDir
// globs → plugin.MasterSource (local path or http(s) for ffmpeg -i).
func resolveVideoPath(ctx context.Context, v *db.Video, downloadsDir string) (string, func()) {
	if v.VideoPath != nil {
		p := strings.TrimSpace(*v.VideoPath)
		// A missing preview must never fall through to the old, shorter
		// archive. That would mark live audio beyond its end as silence.
		if v.IngestOpen && livedvr.IsPreview(uuidString(v.ID), p) {
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && mediaProbeOK(ctx, p) {
				return p, nil
			}
			return "", nil
		}
		if p != "" && !spoolPartPath(p) {
			if _, err := os.Stat(p); err == nil {
				if !tsMasterPath(p) || mediaProbeOK(ctx, p) {
					return p, nil
				}
			} else if os.Getenv("R2_PUBLIC_URL") != "" || os.Getenv("R2_SIGNING_SECRET") != "" {
				// In Live, VideoPath may be the private R2 object key. Once remote
				// media is configured, an invalid key must fail closed rather than
				// falling through to an unrelated local or public source.
				if src, err := configuredPrivateMasterURL(p, time.Now()); err == nil {
					return src, nil
				}
				return "", nil
			}
		}
	}
	id := uuidString(v.ID)
	if p, ok := plugin.LocalMaster(id); ok && !spoolPartPath(p) && !tsMasterPath(p) {
		return p, nil
	}
	dir := filepath.Join(downloadsDir, id)
	for _, ext := range videoExts {
		p := filepath.Join(dir, id+".video"+ext)
		if spoolPartPath(p) || tsMasterPath(p) {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	matches, _ := filepath.Glob(filepath.Join(dir, id+".video.*"))
	for _, p := range matches {
		if spoolPartPath(p) || tsMasterPath(p) {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}

	src, cleanup, err := plugin.MasterSource(ctx, id)
	if err != nil || strings.TrimSpace(src) == "" {
		if cleanup != nil {
			cleanup()
		}
		return "", nil
	}
	src = strings.TrimSpace(src)
	// extractWav16k shells ffmpeg -i, which accepts http(s); pass through.
	return src, cleanup
}
