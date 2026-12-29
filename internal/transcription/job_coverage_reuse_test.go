package transcription

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestReuseExistingFullKeepsOneWhisperPass(t *testing.T) {
	videoID := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	succeeded := &db.MlJob{ID: pgtype.UUID{Bytes: [16]byte{2}, Valid: true}, Kind: plugin.KindTranscribe, Status: "succeeded", PromptVersion: "asr-v1"}
	store := &reuseFixture{
		video:      &db.Video{DurationSeconds: int32Ptr(10000)},
		transcript: &db.VideoTranscript{Text: "welcome back", Cues: []byte(`[{"start":0,"end":100,"text":"welcome back"}]`), Coverage: []byte(`[[0,100]]`)},
		jobs:       []*db.MlJob{succeeded},
	}
	if job, reused, err := ReuseExistingFull(context.Background(), store, videoID); err != nil || reused || job != nil {
		t.Fatalf("low coverage without words reused=%v job=%v err=%v", reused, job, err)
	}
	store.transcript.Coverage = []byte(`[[0,10000]]`)
	if job, reused, err := ReuseExistingFull(context.Background(), store, videoID); err != nil || reused || job != nil {
		t.Fatalf("full caption coverage without word times reused=%v job=%v err=%v", reused, job, err)
	}
	store.transcript.Cues = []byte(`[{"start":0,"end":2,"text":"hello there","words":[{"w":"hello","start":0,"end":1}]}` + "]")
	store.transcript.Coverage = []byte(`[[0,100]]`)
	job, reused, err := ReuseExistingFull(context.Background(), store, videoID)
	if err != nil || !reused || job != succeeded {
		t.Fatalf("word timings reused=%v job=%v err=%v", reused, job, err)
	}

	start := 0.0
	end := 30.0
	store.jobs = []*db.MlJob{{ID: pgtype.UUID{Bytes: [16]byte{9}, Valid: true}, Kind: plugin.KindTranscribe, Status: "queued", PromptVersion: "asr-v1", RangeStart: &start, RangeEnd: &end}}
	store.transcript = &db.VideoTranscript{Text: "welcome back", Cues: []byte(`[{"start":0,"end":100,"text":"welcome back"}]`), Coverage: []byte(`[[0,100]]`)}
	store.newID = pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	created, _, handled, err := EnqueueIfIncomplete(context.Background(), store, videoID)
	if err != nil || !handled || created == nil || created.PromptVersion != RetryPromptVersion {
		t.Fatalf("slice blocked gap fill: created=%+v handled=%v err=%v", created, handled, err)
	}
	store.jobs = append(store.jobs, created)
	store.jobs[len(store.jobs)-1].Status = "succeeded"
	again, createdAgain, handled, err := EnqueueIfIncomplete(context.Background(), store, videoID)
	if err != nil || createdAgain || !handled || again == nil || again.PromptVersion != RetryPromptVersion {
		t.Fatalf("second gap fill created=%v handled=%v again=%+v err=%v", createdAgain, handled, again, err)
	}
}

func TestRetryExistingTranscribe(t *testing.T) {
	if !RetryExistingTranscribe(false, "failed") || !RetryExistingTranscribe(false, "cancelled") {
		t.Fatal("a finished failure should queue again")
	}
	if RetryExistingTranscribe(false, "retry_wait") || RetryExistingTranscribe(false, "processing") || RetryExistingTranscribe(false, "succeeded") {
		t.Fatal("a waiting or live job should stay put until restart is asked")
	}
	if !RetryExistingTranscribe(true, "retry_wait") || !RetryExistingTranscribe(true, "paused") {
		t.Fatal("restart should queue a waiting job")
	}
	if RetryExistingTranscribe(true, "processing") || RetryExistingTranscribe(true, "succeeded") || RetryExistingTranscribe(true, "queued") {
		t.Fatal("restart should not reclaim a job that is already running or done")
	}
}

func TestFreshTranscribePromptIsStable(t *testing.T) {
	if FreshTranscribePrompt() != "asr-v1:retry" || FreshTranscribePrompt() != FreshTranscribePrompt() {
		t.Fatalf("prompt = %q", FreshTranscribePrompt())
	}
}

type reuseFixture struct {
	video      *db.Video
	transcript *db.VideoTranscript
	jobs       []*db.MlJob
	newID      pgtype.UUID
}

func (f *reuseFixture) GetVideoByID(context.Context, pgtype.UUID) (*db.Video, error) {
	return f.video, nil
}

func (f *reuseFixture) GetVideoTranscript(context.Context, pgtype.UUID) (*db.VideoTranscript, error) {
	if f.transcript == nil {
		return nil, pgx.ErrNoRows
	}
	return f.transcript, nil
}

func (f *reuseFixture) ListMLJobsForVideo(context.Context, pgtype.UUID) ([]*db.MlJob, error) {
	return f.jobs, nil
}

func (f *reuseFixture) EnqueueGenerationRetry(_ context.Context, arg *db.EnqueueGenerationRetryParams) (*db.MlJob, error) {
	if arg == nil || arg.PromptVersion != RetryPromptVersion {
		return nil, errors.New("unexpected retry")
	}
	return &db.MlJob{ID: f.newID, VideoID: arg.VideoID, Kind: arg.Kind, Status: "queued", PromptVersion: arg.PromptVersion}, nil
}

func int32Ptr(v int32) *int32 { return &v }
