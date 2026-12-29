package main

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/transcription"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestOnePercentCoverageFailsAndReenqueuesNewJob(t *testing.T) {
	const duration = 10000.0
	coverage := []byte(`[[0,100]]`)
	cues := []byte(`[{"start":0,"end":100,"text":"welcome back"}]`)
	err := transcribeCompletionError(duration, coverage, cues, "welcome back")
	if !errors.Is(err, transcription.ErrCoverageLow) {
		t.Fatalf("completion error = %v", err)
	}
	status, last, retry := mlJobOutcome(err, 0)
	if status != "failed" || last != "coverage_low" || retry != 0 {
		t.Fatalf("1%% coverage status=%s last=%q retry=%d", status, last, retry)
	}
	if again, _, retry := mlJobOutcome(err, 5); again != "failed" || retry != 0 {
		t.Fatalf("retries must stay failed, status=%s retry=%d", again, retry)
	}
	if err := transcribeCompletionError(duration, []byte(`[[0,9000]]`), cues, "welcome back"); err != nil {
		t.Fatalf("90%% coverage should succeed, err=%v", err)
	}
	if err := transcribeCompletionError(duration, nil, []byte(`[{"start":0,"end":600,"text":"[no audio]"}]`), "[no audio]"); err != nil {
		t.Fatalf("silence placeholder should succeed, err=%v", err)
	}

	oldID := coverageUUID(t, "22222222-2222-2222-2222-222222222222")
	videoID := coverageUUID(t, "11111111-1111-1111-1111-111111111111")
	store := &coverageEnqueueFixture{
		video:      &db.Video{DurationSeconds: int32Ptr(10000)},
		transcript: &db.VideoTranscript{Text: "welcome back", Cues: cues, Coverage: coverage},
		jobs:       []*db.MlJob{{ID: oldID, Kind: plugin.KindTranscribe, Status: "succeeded", PromptVersion: "asr-v1"}},
		newID:      coverageUUID(t, "33333333-3333-3333-3333-333333333333"),
	}
	job, created, handled, err := transcription.EnqueueIfIncomplete(context.Background(), store, videoID)
	if err != nil {
		t.Fatal(err)
	}
	if !handled || !created || job == nil || job.ID == oldID || job.Status != "queued" {
		t.Fatalf("re-enqueue created=%v handled=%v job=%+v", created, handled, job)
	}
	if store.enqueued == nil || store.enqueued.Kind != plugin.KindTranscribe || store.enqueued.PromptVersion == "asr-v1" || store.enqueued.PromptVersion == "" {
		t.Fatalf("new identity = %+v", store.enqueued)
	}

	store.jobs = append(store.jobs, job)
	store.enqueued = nil
	again, created, handled, err := transcription.EnqueueIfIncomplete(context.Background(), store, videoID)
	if err != nil || created || !handled || again == nil || again.ID != job.ID || store.enqueued != nil {
		t.Fatalf("in-flight re-enqueue created=%v handled=%v again=%+v enqueued=%v err=%v", created, handled, again, store.enqueued, err)
	}
}

type coverageEnqueueFixture struct {
	video      *db.Video
	transcript *db.VideoTranscript
	jobs       []*db.MlJob
	enqueued   *db.EnqueueGenerationRetryParams
	newID      pgtype.UUID
}

func (f *coverageEnqueueFixture) GetVideoByID(context.Context, pgtype.UUID) (*db.Video, error) {
	return f.video, nil
}

func (f *coverageEnqueueFixture) GetVideoTranscript(context.Context, pgtype.UUID) (*db.VideoTranscript, error) {
	return f.transcript, nil
}

func (f *coverageEnqueueFixture) ListMLJobsForVideo(context.Context, pgtype.UUID) ([]*db.MlJob, error) {
	return f.jobs, nil
}

func (f *coverageEnqueueFixture) EnqueueGenerationRetry(_ context.Context, arg *db.EnqueueGenerationRetryParams) (*db.MlJob, error) {
	if arg == nil {
		return nil, errors.New("missing params")
	}
	copied := *arg
	f.enqueued = &copied
	return &db.MlJob{
		ID:            f.newID,
		VideoID:       arg.VideoID,
		Kind:          arg.Kind,
		Status:        "queued",
		PromptVersion: arg.PromptVersion,
	}, nil
}

func coverageUUID(t *testing.T, raw string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(raw); err != nil {
		t.Fatal(err)
	}
	return id
}

func int32Ptr(v int32) *int32 { return &v }
