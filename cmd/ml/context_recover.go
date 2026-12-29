package main

import (
	"context"
	"log/slog"
	"strings"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
)

const (
	contextActionWait          = "wait"
	contextActionExplain       = "explain"
	contextActionRequeueCue    = "requeue_cue"
	contextActionEnqueuePrereq = "enqueue_prereq"
	contextActionGapFill       = "gap_fill"
)

type contextHoldView struct {
	Reason          string
	LatestStatus    string
	LatestError     string
	VideoPath       string
	AttemptCap      int32
	Active          bool
	FailedCue       bool
	TranscriptReady bool
}

// contextPrerequisiteAction chooses a recovery for one waiting context job.
// Cancelled work, a missing file, and coverage_low stay explained.
// A failed speaker or sound-event job that stopped on an unusable cue can be queued again.
// A transcript that does not span the file gets the existing gap-fill caption job.
func contextPrerequisiteAction(h contextHoldView) string {
	switch {
	case strings.HasPrefix(h.Reason, "cancelled:"),
		strings.HasPrefix(h.Reason, "missing_file:"),
		strings.HasPrefix(h.Reason, "coverage_low:"):
		return contextActionExplain
	case h.Active:
		return contextActionWait
	case h.Reason == "dependency:audio_events" || h.Reason == "dependency:diarize":
		if h.FailedCue && h.AttemptCap < 6 {
			return contextActionRequeueCue
		}
		if strings.TrimSpace(h.VideoPath) != "" && h.LatestStatus == "" {
			return contextActionEnqueuePrereq
		}
		return contextActionWait
	case h.Reason == "dependency:transcribe":
		if h.TranscriptReady {
			return contextActionWait
		}
		if strings.TrimSpace(h.VideoPath) == "" || strings.HasPrefix(h.LatestError, "waiting_assets:") || strings.TrimSpace(h.LatestError) == "coverage_low" {
			return contextActionExplain
		}
		if h.LatestStatus == "queued" || h.LatestStatus == "processing" || h.LatestStatus == "waiting_model" || h.LatestStatus == "waiting_assets" || h.LatestStatus == "retry_wait" || h.LatestStatus == "paused" {
			return contextActionWait
		}
		return contextActionGapFill
	default:
		return contextActionWait
	}
}

func recoverWaitingContext(ctx context.Context, dbc *db.DatabaseConnection) error {
	if dbc == nil {
		return nil
	}
	q := dbc.Queries(ctx)
	holds, err := q.ListQueuedContextHolds(ctx)
	if err != nil {
		return err
	}
	seen := map[string]struct{}{}
	cueRequeues := 0
	gapFills := 0
	for _, hold := range holds {
		if hold == nil || !hold.VideoID.Valid {
			continue
		}
		key := hold.VideoID.String() + "|" + hold.WaitReason
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		jobs, err := q.ListMLJobsForVideo(ctx, hold.VideoID)
		if err != nil {
			slog.Warn("context prerequisite jobs", "video_id", hold.VideoID.String(), "error", err)
			continue
		}
		video, err := q.GetVideoByID(ctx, hold.VideoID)
		if err != nil {
			slog.Warn("context prerequisite video", "video_id", hold.VideoID.String(), "error", err)
			continue
		}
		kind := contextHoldKind(hold.WaitReason)
		view := contextHoldFromJobs(hold.WaitReason, videoPath(video), jobs, kind)
		if kind == "transcribe" {
			if tr, terr := q.GetVideoTranscript(ctx, hold.VideoID); terr == nil && tr != nil && tr.AnalysisReady {
				view.TranscriptReady = true
			}
		}
		switch contextPrerequisiteAction(view) {
		case contextActionEnqueuePrereq:
			if cueRequeues >= 5 {
				continue
			}
			var qerr error
			if kind == "audio_events" {
				qerr = maybeEnqueueAudioEvents(ctx, dbc, hold.VideoID)
			} else if kind == "diarize" {
				qerr = maybeEnqueueDiarize(ctx, dbc, hold.VideoID)
			}
			if qerr != nil {
				slog.Warn("enqueue missing context prerequisite", "video_id", hold.VideoID.String(), "kind", kind, "error", qerr)
				continue
			}
			cueRequeues++
			slog.Info("queued missing prerequisite for waiting context", "video_id", hold.VideoID.String(), "kind", kind)
		case contextActionRequeueCue:
			if cueRequeues >= 5 {
				continue
			}
			row := failedCueJob(jobs, kind)
			if row == nil {
				continue
			}
			if err := q.RequeueMLJob(ctx, requeueParams(row)); err != nil {
				slog.Warn("requeue context prerequisite", "video_id", hold.VideoID.String(), "kind", kind, "error", err)
				continue
			}
			cueRequeues++
			slog.Info("requeued failed prerequisite for waiting context", "video_id", hold.VideoID.String(), "kind", kind, "job_id", row.ID.String())
		case contextActionGapFill:
			if gapFills >= 5 {
				continue
			}
			_, created, _, err := transcription.EnqueueIfIncomplete(ctx, q, hold.VideoID)
			if err != nil {
				slog.Warn("gap-fill captions for waiting context", "video_id", hold.VideoID.String(), "error", err)
				continue
			}
			if created {
				gapFills++
				slog.Info("queued caption gap-fill for waiting context", "video_id", hold.VideoID.String())
			}
		}
	}
	return nil
}

func contextHoldKind(reason string) string {
	if i := strings.LastIndex(reason, ":"); i >= 0 && i+1 < len(reason) {
		return reason[i+1:]
	}
	return ""
}

func contextHoldFromJobs(reason, path string, jobs []*db.MlJob, kind string) contextHoldView {
	view := contextHoldView{Reason: reason, VideoPath: path}
	var latest *db.MlJob
	for _, job := range jobs {
		if job == nil || job.Kind != kind {
			continue
		}
		if upstreamActive(job.Status) {
			view.Active = true
		}
		if latest == nil || job.UpdatedAt.Time.After(latest.UpdatedAt.Time) {
			latest = job
		}
	}
	if latest != nil {
		view.LatestStatus = latest.Status
		view.LatestError = latest.LastError
	}
	if failed := failedCueJob(jobs, kind); failed != nil {
		view.FailedCue = true
		view.AttemptCap = failed.AttemptCapCount
	}
	return view
}

func failedCueJob(jobs []*db.MlJob, kind string) *db.MlJob {
	var newest *db.MlJob
	for _, job := range jobs {
		if job == nil || job.Kind != kind || job.Status != "failed" {
			continue
		}
		if newest == nil || job.UpdatedAt.Time.After(newest.UpdatedAt.Time) {
			newest = job
		}
	}
	if newest == nil || !strings.HasPrefix(newest.LastError, "invalid cue interval") || newest.AttemptCapCount >= 6 {
		return nil
	}
	return newest
}

func upstreamActive(status string) bool {
	switch status {
	case "queued", "processing", "waiting_model", "waiting_assets", "retry_wait", "paused":
		return true
	default:
		return false
	}
}

func videoPath(video *db.Video) string {
	if video == nil || video.VideoPath == nil {
		return ""
	}
	return *video.VideoPath
}

func requeueParams(row *db.MlJob) *db.RequeueMLJobParams {
	return &db.RequeueMLJobParams{
		VideoID:        row.VideoID,
		Kind:           row.Kind,
		TranscriptHash: row.TranscriptHash,
		InputHash:      row.InputHash,
		ModelDigest:    row.ModelDigest,
		PromptVersion:  row.PromptVersion,
	}
}
