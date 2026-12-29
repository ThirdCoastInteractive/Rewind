package contextwindow

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/runtimecfg"
	"thirdcoast.systems/rewind/pkg/captions"
	"thirdcoast.systems/rewind/pkg/plugin"
)

// coverageDB is the read and insert path for a short context-window enqueue.
type coverageDB interface {
	coverageReader
	GetVideoTranscript(ctx context.Context, videoID pgtype.UUID) (*db.VideoTranscript, error)
	GetVideoByID(ctx context.Context, id pgtype.UUID) (*db.Video, error)
	ListMLJobsForVideo(ctx context.Context, videoID pgtype.UUID) ([]*db.MlJob, error)
	GetTranscriptFingerprint(ctx context.Context, videoID pgtype.UUID) (string, error)
	EnqueueGenerationRetry(ctx context.Context, arg *db.EnqueueGenerationRetryParams) (*db.MlJob, error)
	SupersedeStaleContextJobs(ctx context.Context, arg *db.SupersedeStaleContextJobsParams) error
}

// EnqueueFreshIfShort queues a new context-window job when windows are missing
// or cover under MinCoverage of the transcript. An in-flight job is returned
// as-is. A succeeded job id is never reused. created is true only for a new row.
// No transcript, or a transcript that is still being written, queues nothing.
func EnqueueFreshIfShort(ctx context.Context, q *db.Queries, videoID pgtype.UUID) (*db.MlJob, bool, error) {
	if q == nil || !videoID.Valid || runtimecfg.Bool(ctx, "ml.paused") {
		return nil, false, nil
	}
	v, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		return nil, false, err
	}
	if v.IngestOpen {
		tr, err := q.GetVideoTranscript(ctx, videoID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		hash, created, err := queueLiveChunk(ctx, q, videoID, v, tr)
		if err != nil || hash == "" {
			return nil, false, err
		}
		row, err := q.GetMLJobByKey(ctx, &db.GetMLJobByKeyParams{VideoID: videoID, Kind: plugin.KindContext, TranscriptHash: hash})
		return row, created, err
	}
	return enqueueFresh(ctx, q, videoID)
}

func enqueueFresh(ctx context.Context, q coverageDB, videoID pgtype.UUID) (*db.MlJob, bool, error) {
	if q == nil || !videoID.Valid {
		return nil, false, nil
	}
	transcript, err := q.GetVideoTranscript(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if transcript == nil || !captions.TranscriptHasSpeech(transcript.Text, transcript.Cues) {
		return nil, false, nil
	}
	video, err := q.GetVideoByID(ctx, videoID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}
	open := video != nil && video.IngestOpen
	var duration *int32
	measureCues, measureCoverage := transcript.Cues, transcript.Coverage
	prompt := FreshPromptVersion()
	if open {
		// Landed cues only. Do not call the full-file gate, and do not treat
		// this prefix as the finished file.
		if !PrefixEligible(true, video.PlayableThrough, transcript.Cues) {
			return nil, false, nil
		}
		measureCues = landedCuesJSON(video.PlayableThrough, transcript.Cues)
		measureCoverage = nil
		prompt = FreshPrefixPromptVersion()
	} else if video != nil {
		duration = video.DurationSeconds
	}
	if !open && !transcriptReady(duration, transcript.Coverage, transcript.Cues) {
		return nil, false, nil
	}
	cov, err := MeasureVideo(ctx, q, videoID, measureCues, measureCoverage)
	if err != nil {
		return nil, false, err
	}
	if cov.Ready {
		return nil, false, nil
	}
	jobs, err := q.ListMLJobsForVideo(ctx, videoID)
	if err != nil {
		return nil, false, err
	}
	hash, err := q.GetTranscriptFingerprint(ctx, videoID)
	if err != nil {
		return nil, false, err
	}
	plan := PlanEnqueue(cov, hash, jobsForCoverage(jobs, open))
	if plan.KeepID != "" {
		for _, job := range jobs {
			if job != nil && jobIDText(job.ID) == plan.KeepID {
				return job, false, nil
			}
		}
	}
	if !plan.Create {
		return nil, false, nil
	}
	row, err := q.EnqueueGenerationRetry(ctx, &db.EnqueueGenerationRetryParams{
		VideoID:        videoID,
		Kind:           plugin.KindContext,
		TranscriptHash: hash,
		PromptVersion:  prompt,
	})
	if err != nil {
		return nil, false, err
	}
	if row == nil || !row.ID.Valid {
		return nil, false, fmt.Errorf("context window enqueue did not create a job")
	}
	newID := jobIDText(row.ID)
	for _, job := range jobs {
		if job != nil && job.Kind == plugin.KindContext && job.Status == "succeeded" && jobIDText(job.ID) == newID {
			return nil, false, fmt.Errorf("context window enqueue reused a succeeded job")
		}
	}
	if err := q.SupersedeStaleContextJobs(ctx, &db.SupersedeStaleContextJobsParams{VideoID: videoID, TranscriptHash: hash, InputHash: ""}); err != nil {
		return nil, false, err
	}
	return row, true, nil
}

func jobsForCoverage(jobs []*db.MlJob, open bool) []JobSnap {
	if !open {
		return jobSnaps(jobs)
	}
	out := make([]JobSnap, 0, len(jobs))
	for _, job := range jobs {
		if job == nil || !prefixPrompt(job.PromptVersion) {
			continue
		}
		out = append(out, JobSnap{ID: jobIDText(job.ID), Kind: job.Kind, Status: job.Status, TranscriptHash: job.TranscriptHash})
	}
	return out
}

func jobSnaps(jobs []*db.MlJob) []JobSnap {
	out := make([]JobSnap, 0, len(jobs))
	for _, job := range jobs {
		if job == nil {
			continue
		}
		out = append(out, JobSnap{ID: jobIDText(job.ID), Kind: job.Kind, Status: job.Status, TranscriptHash: job.TranscriptHash})
	}
	return out
}
