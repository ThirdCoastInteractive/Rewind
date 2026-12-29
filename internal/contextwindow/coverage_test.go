package contextwindow

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/plugin"
)

func TestMeasureContextCoverageThreshold(t *testing.T) {
	cues := []byte(`[{"start":0,"end":100,"text":"hello"}]`)
	missing := Measure(cues, nil, nil)
	if missing.Ready || missing.Cause != CauseMissing || missing.DurationS != 100 {
		t.Fatalf("zero windows: %+v", missing)
	}
	partial := Measure(cues, nil, []Span{{Start: 0, End: 50}})
	if partial.Ready || partial.Cause != CausePartial || partial.CoveredS != 50 {
		t.Fatalf("partial: %+v", partial)
	}
	full := Measure(cues, nil, []Span{{Start: 0, End: 95}})
	if !full.Ready || full.Cause != "" {
		t.Fatalf("95 percent: %+v", full)
	}
	overlap := Measure(cues, nil, []Span{{Start: 0, End: 60}, {Start: 50, End: 96}})
	if !overlap.Ready || overlap.CoveredS != 96 {
		t.Fatalf("overlap: %+v", overlap)
	}
	gap := Measure(cues, nil, []Span{{Start: 0, End: 40}, {Start: 50, End: 100}})
	if gap.Ready || gap.Cause != CausePartial || gap.CoveredS != 90 {
		t.Fatalf("gap: %+v", gap)
	}
	spans := WindowSpans([]*db.ContextWindow{
		{StartTs: 0, EndTs: 100, Kind: "short"},
		{StartTs: 0, EndTs: 100, Kind: "window", Stale: true},
		{StartTs: 0, EndTs: 10, Kind: "window"},
	})
	chapters := Measure(cues, nil, spans)
	if chapters.Ready || chapters.Cause != CausePartial || chapters.CoveredS != 10 {
		t.Fatalf("chapters: %+v spans=%v", chapters, spans)
	}
}

func TestMeasureExcludingOnlyCountsEligibleSeconds(t *testing.T) {
	for _, tc := range []struct {
		name              string
		windows, skipped  []Span
		eligible, covered float64
		cause             string
	}{
		{"overlaps and bounds", []Span{{-1, 40}, {30, 65}, {75, 105}}, []Span{{60, 80}, {-20, 10}, {50, 70}, {90, 150}}, 50, 50, ""},
		{"gap inside skips", []Span{{0, 45}, {75, 100}}, []Span{{50, 80}, {40, 55}, {0, 10}, {80, 83}}, 47, 47, ""},
		{"partial outside skips", []Span{{0, 35}, {75, 100}}, []Span{{50, 80}, {40, 55}, {0, 10}, {80, 83}}, 47, 42, CausePartial},
		{"chapter inside skip", []Span{{10, 20}}, []Span{{0, 30}}, 70, 0, CauseMissing},
		{"all skipped", []Span{{0, 100}}, []Span{{25, 100}, {0, 40}}, 0, 0, CauseMissing},
		{"no chapters", nil, []Span{{0, 97}}, 3, 0, CauseMissing},
		{"exact threshold", []Span{{20, 96}}, []Span{{0, 20}}, 80, 76, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := MeasureExcluding(nil, []byte(`[[0,100]]`), tc.windows, tc.skipped)
			if got.DurationS != tc.eligible || got.CoveredS != tc.covered || got.Cause != tc.cause || got.Ready != (tc.cause == "") {
				t.Fatalf("coverage %+v", got)
			}
		})
	}
}

func TestEnqueueFreshExcludesOnlySkippedGaps(t *testing.T) {
	id := mustUUID(t, "11111111-1111-1111-1111-111111111111")
	store := newCoverageFixture(mustUUID(t, "22222222-2222-2222-2222-222222222222"))
	store.windows = []*db.ContextWindow{{StartTs: 0, EndTs: 40}, {StartTs: 60, EndTs: 100}}
	store.skipped = []*db.VideoProcessingDeadzone{{StartSeconds: 40, EndSeconds: 60}}
	if job, created, err := enqueueFresh(context.Background(), store, id); err != nil || created || job != nil || store.enqueued != nil {
		t.Fatalf("retried intentional gap: created=%v job=%+v err=%v", created, job, err)
	}
	store.skipped[0].EndSeconds = 50
	if job, created, err := enqueueFresh(context.Background(), store, id); err != nil || !created || job == nil {
		t.Fatalf("missed real gap: created=%v job=%+v err=%v", created, job, err)
	}
}

func TestFreshPromptVersionIsNotTheSucceededIdentity(t *testing.T) {
	fresh := FreshPromptVersion()
	if fresh == PromptVersion || GenerationVersion(fresh) != fresh {
		t.Fatalf("fresh identity collapsed: %s", fresh)
	}
}

func TestEnqueueMissingQueuesNewContextJobWhenTranscriptHasZeroWindows(t *testing.T) {
	succeeded := mustUUID(t, "22222222-2222-2222-2222-222222222222")
	videoID := mustUUID(t, "11111111-1111-1111-1111-111111111111")
	store := newCoverageFixture(succeeded)
	store.windows = nil

	job, created, err := enqueueFresh(context.Background(), store, videoID)
	if err != nil {
		t.Fatal(err)
	}
	if !created || job == nil || job.Status != "queued" {
		t.Fatalf("created=%v job=%+v", created, job)
	}
	if job.ID == succeeded || store.enqueued == nil || store.enqueued.PromptVersion == PromptVersion {
		t.Fatalf("reused succeeded job id=%s prompt=%v", jobIDText(job.ID), store.enqueued)
	}
	if GenerationVersion(store.enqueued.PromptVersion) != store.enqueued.PromptVersion {
		t.Fatalf("worker would collapse %s onto the succeeded set", store.enqueued.PromptVersion)
	}
	if store.enqueued.Kind != plugin.KindContext {
		t.Fatalf("kind %s", store.enqueued.Kind)
	}
	cov := Measure(store.transcript.Cues, store.transcript.Coverage, WindowSpans(store.windows))
	if cov.Ready || cov.Cause != CauseMissing {
		t.Fatalf("readiness: %+v", cov)
	}
}

func TestEnqueueMissingQueuesNewJobWhenContextCoverageIsPartial(t *testing.T) {
	succeeded := mustUUID(t, "22222222-2222-2222-2222-222222222222")
	videoID := mustUUID(t, "11111111-1111-1111-1111-111111111111")
	store := newCoverageFixture(succeeded)
	store.windows = []*db.ContextWindow{{StartTs: 0, EndTs: 40, Kind: "window"}}

	job, created, err := enqueueFresh(context.Background(), store, videoID)
	if err != nil {
		t.Fatal(err)
	}
	if !created || job == nil || job.ID == succeeded {
		t.Fatalf("created=%v job=%+v", created, job)
	}
	cov := Measure(store.transcript.Cues, store.transcript.Coverage, WindowSpans(store.windows))
	if cov.Ready || cov.Cause != CausePartial {
		t.Fatalf("readiness: %+v", cov)
	}
}

func TestOpenPrefixEnqueueDoesNotUseTheFullFileGate(t *testing.T) {
	succeeded := mustUUID(t, "22222222-2222-2222-2222-222222222222")
	videoID := mustUUID(t, "11111111-1111-1111-1111-111111111111")
	store := newCoverageFixture(succeeded)
	through := 300.0
	store.video = &db.Video{IngestOpen: true, PlayableThrough: &through}
	store.transcript = &db.VideoTranscript{
		Text:     "hello from the open download",
		Cues:     []byte(`[{"start":0,"end":280,"text":"hello from the open download"}]`),
		Coverage: []byte(`[[0,280]]`),
	}
	store.windows = nil

	if transcriptReady(store.video.DurationSeconds, store.transcript.Coverage, store.transcript.Cues) {
		t.Fatal("nil duration was full-file ready")
	}
	job, created, err := enqueueFresh(context.Background(), store, videoID)
	if err != nil {
		t.Fatal(err)
	}
	if !created || job == nil || store.enqueued == nil {
		t.Fatalf("created=%v job=%+v enqueued=%v", created, job, store.enqueued)
	}
	if store.enqueued.PromptVersion == PromptVersion || fullFilePrompt(store.enqueued.PromptVersion) || !prefixPrompt(store.enqueued.PromptVersion) {
		t.Fatalf("prefix job used the full-file prompt: %s", store.enqueued.PromptVersion)
	}
	if GenerationVersion(store.enqueued.PromptVersion) != store.enqueued.PromptVersion {
		t.Fatalf("worker would collapse %s onto the full-file pass", store.enqueued.PromptVersion)
	}

	store.enqueued = nil
	store.windows = []*db.ContextWindow{{StartTs: 0, EndTs: 280, Kind: "window"}}
	job, created, err = enqueueFresh(context.Background(), store, videoID)
	if err != nil || created || job != nil || store.enqueued != nil {
		t.Fatalf("covered prefix err=%v created=%v job=%+v enqueued=%v", err, created, job, store.enqueued)
	}

	store.video.IngestOpen = false
	store.windows = nil
	job, created, err = enqueueFresh(context.Background(), store, videoID)
	if err != nil || created || job != nil || store.enqueued != nil {
		t.Fatalf("closed partial err=%v created=%v job=%+v enqueued=%v", err, created, job, store.enqueued)
	}
}

func TestOpenPrefixKeepsItsOwnActiveJob(t *testing.T) {
	succeeded := mustUUID(t, "22222222-2222-2222-2222-222222222222")
	active := mustUUID(t, "44444444-4444-4444-4444-444444444444")
	videoID := mustUUID(t, "11111111-1111-1111-1111-111111111111")
	store := newCoverageFixture(succeeded)
	through := 300.0
	store.video = &db.Video{IngestOpen: true, PlayableThrough: &through}
	store.transcript = &db.VideoTranscript{
		Text: "hello",
		Cues: []byte(`[{"start":0,"end":280,"text":"hello"}]`),
	}
	store.windows = nil
	store.jobs = append(store.jobs, &db.MlJob{ID: active, Kind: plugin.KindContext, Status: "queued", PromptVersion: PrefixPromptVersion})

	job, created, err := enqueueFresh(context.Background(), store, videoID)
	if err != nil || created || job == nil || job.ID != active || store.enqueued != nil {
		t.Fatalf("active prefix err=%v created=%v job=%+v enqueued=%v", err, created, job, store.enqueued)
	}
}

func TestEnqueueMissingLeavesCoveredTranscriptAndKeepsActiveJob(t *testing.T) {
	succeeded := mustUUID(t, "22222222-2222-2222-2222-222222222222")
	active := mustUUID(t, "44444444-4444-4444-4444-444444444444")
	videoID := mustUUID(t, "11111111-1111-1111-1111-111111111111")
	store := newCoverageFixture(succeeded)
	store.windows = []*db.ContextWindow{{StartTs: 0, EndTs: 100, Kind: "window"}}

	job, created, err := enqueueFresh(context.Background(), store, videoID)
	if err != nil || created || job != nil || store.enqueued != nil {
		t.Fatalf("covered err=%v created=%v job=%+v enqueued=%v", err, created, job, store.enqueued)
	}

	store.windows = nil
	store.jobs = append(store.jobs, &db.MlJob{ID: active, Kind: plugin.KindContext, Status: "queued"})
	job, created, err = enqueueFresh(context.Background(), store, videoID)
	if err != nil || created || job == nil || job.ID != active || store.enqueued != nil {
		t.Fatalf("active err=%v created=%v job=%+v enqueued=%v", err, created, job, store.enqueued)
	}
}

func TestEnqueueMissingDoesNotBypassFailedRetryCap(t *testing.T) {
	failed := mustUUID(t, "55555555-5555-5555-5555-555555555555")
	videoID := mustUUID(t, "11111111-1111-1111-1111-111111111111")
	store := newCoverageFixture(failed)
	store.windows = []*db.ContextWindow{{StartTs: 0, EndTs: 7, Kind: "window"}}
	store.jobs = append(store.jobs, &db.MlJob{
		ID: failed, Kind: plugin.KindContext, Status: "failed", TranscriptHash: "fingerprint",
	})

	job, created, err := enqueueFresh(context.Background(), store, videoID)
	if err != nil || created || job != nil || store.enqueued != nil {
		t.Fatalf("failed retry cap was bypassed: err=%v created=%v job=%+v", err, created, job)
	}
}

type coverageFixture struct {
	transcript *db.VideoTranscript
	video      *db.Video
	windows    []*db.ContextWindow
	skipped    []*db.VideoProcessingDeadzone
	jobs       []*db.MlJob
	enqueued   *db.EnqueueGenerationRetryParams
	newID      pgtype.UUID
}

func newCoverageFixture(succeeded pgtype.UUID) *coverageFixture {
	duration := int32(100)
	return &coverageFixture{
		transcript: &db.VideoTranscript{
			Text:     "hello",
			Cues:     []byte(`[{"start":0,"end":100,"text":"hello"}]`),
			Coverage: []byte(`[[0,100]]`),
		},
		video: &db.Video{DurationSeconds: &duration},
		jobs:  []*db.MlJob{{ID: succeeded, Kind: plugin.KindContext, Status: "succeeded", PromptVersion: PromptVersion}},
		newID: mustUUID(nil, "33333333-3333-3333-3333-333333333333"),
	}
}

func (f *coverageFixture) GetVideoTranscript(context.Context, pgtype.UUID) (*db.VideoTranscript, error) {
	return f.transcript, nil
}

func (f *coverageFixture) GetVideoByID(context.Context, pgtype.UUID) (*db.Video, error) {
	return f.video, nil
}

func (f *coverageFixture) ListContextWindowsByVideo(context.Context, pgtype.UUID) ([]*db.ContextWindow, error) {
	return f.windows, nil
}

func (f *coverageFixture) ListProcessingDeadzones(context.Context, pgtype.UUID) ([]*db.VideoProcessingDeadzone, error) {
	return f.skipped, nil
}

func (f *coverageFixture) ListMLJobsForVideo(context.Context, pgtype.UUID) ([]*db.MlJob, error) {
	return f.jobs, nil
}

func (f *coverageFixture) GetTranscriptFingerprint(context.Context, pgtype.UUID) (string, error) {
	return "fingerprint", nil
}

func (f *coverageFixture) EnqueueGenerationRetry(_ context.Context, arg *db.EnqueueGenerationRetryParams) (*db.MlJob, error) {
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

func (f *coverageFixture) SupersedeStaleContextJobs(context.Context, *db.SupersedeStaleContextJobsParams) error {
	return nil
}

func mustUUID(t *testing.T, raw string) pgtype.UUID {
	if t != nil {
		t.Helper()
	}
	var id pgtype.UUID
	if err := id.Scan(raw); err != nil {
		if t == nil {
			panic(err)
		}
		t.Fatal(err)
	}
	return id
}
