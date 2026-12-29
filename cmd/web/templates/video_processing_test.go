package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestVideoProcessingMissingTranscriptAndFailure(t *testing.T) {
	var out bytes.Buffer
	err := VideoProcessing("video", []*db.MlJob{{Kind: "context_windows", Status: "waiting_model", LastError: "model <failed>"}}, nil, templatesAssets(false, 0)).Render(context.Background(), &out)
	if err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"Captions", "No transcript saved yet.", "Needs captions", "model &lt;failed&gt;", "video-processing-grid", "Repairs", "data-indicator:clear-captions", "data-indicator:clear-context", "data-indicator:clear-audio", "data-indicator:deadzone-save", "data-indicator:deadzone-trim", "Sound events", "Rebuild captions", "Rebuild chapters", "Rebuild audio analysis", "Skip this section", "Trim saved results", "face samples, and speech scores", "kind=clear-captions", "kind=clear-context", "kind=clear-audio"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in rendered processing panel", want)
		}
	}
	for _, stale := range []string{"Run missing ML workflows", `id="video-word-times"`, "data-indicator:wfMissing", "data-indicator:clearCaptions", "data-indicator:clearContext", "data-indicator:clearAudio", "data-indicator:deadzoneSave", "data-indicator:deadzoneTrim"} {
		if strings.Contains(html, stale) {
			t.Errorf("unexpected %q in processing panel without a transcript", stale)
		}
	}
	for _, want := range []string{"Run missing analysis", "kind=missing", "Run captions", "kind=captions"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing workflow control %q", want)
		}
	}
}

func TestVideoProcessingShowsArchiveBlockerBeforeRepairs(t *testing.T) {
	var analysis, archive bytes.Buffer
	assets := GeneratedAssets{MediaUnavailable: true, SpeakersOn: true, SoundEventsOn: true}
	if err := VideoProcessing("fixture", nil, nil, assets).Render(context.Background(), &analysis); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(analysis.String(), "Needs source video") || strings.Contains(analysis.String(), "deadzone-save") {
		t.Fatal("processing should explain the missing media and omit media repairs")
	}
	metadata := &db.DownloadJob{ID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, Kind: "metadata", Status: "succeeded"}
	source := &db.DownloadJob{ID: pgtype.UUID{Bytes: [16]byte{2}, Valid: true}, Kind: "video", Status: "succeeded"}
	message := "write captions: input/output error"
	jobs := map[string][]*db.IngestJob{source.ID.String(): {{ID: pgtype.UUID{Bytes: [16]byte{3}, Valid: true}, Status: "failed", LastError: &message}}}
	if err := VideoJobsList([]*db.DownloadJob{metadata, source}, jobs).Render(context.Background(), &archive); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Media ingest failed", "The archive disk returned an I/O error.", "/jobs/" + source.ID.String(), "Metadata only", message} {
		if !strings.Contains(archive.String(), want) {
			t.Errorf("missing %q in archive status", want)
		}
	}
}

func TestVideoProcessingRunningJobCannotRetry(t *testing.T) {
	var out bytes.Buffer
	err := VideoProcessing("video", []*db.MlJob{{Kind: "context_windows", Status: "processing", LockedBy: "worker-1"}}, nil, templatesAssets(true, 12)).Render(context.Background(), &out)
	if err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if strings.Contains(html, "Retry context") || strings.Contains(html, "Rerun context") {
		t.Fatal("running job exposes a duplicate action")
	}
	if strings.Contains(html, "Needs captions") {
		t.Fatal("context stays blocked after a transcript exists")
	}
	for _, want := range []string{"worker-1", "12 context windows saved", "Transcript saved", "Running", "Rerun captions"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestContextNamesTheBlockingSoundEventError(t *testing.T) {
	var out bytes.Buffer
	jobs := []*db.MlJob{
		{Kind: "context_windows", Status: "queued", WaitReason: "dependency:audio_events"},
		{Kind: "audio_events", Status: "retry_wait", LastError: `audio_events HTTP 422: {"error":"audio WAV could not be decoded"}`, RetryAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}},
	}
	if err := VideoProcessing("video", jobs, nil, templatesAssets(true, 0)).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if !strings.Contains(html, "Waiting for sound events · retry scheduled") || !strings.Contains(html, "audio WAV could not be decoded") {
		t.Fatalf("context does not explain why sound events are blocking it: %s", html)
	}
}

func TestVideoProcessingRetainsSavedOutputsAndShowsSpecificFailures(t *testing.T) {
	var out bytes.Buffer
	assets := templatesAssets(true, 4)
	assets.HasSoundEvents = true
	assets.MediaErrors = map[string]string{"seek": "The seek worker could not open the source."}
	jobs := []*db.MlJob{
		{Kind: "transcribe", Status: "waiting_model"},
		{Kind: "audio_events", Status: "failed", LastError: "audio_events HTTP 422: {\"error\":\"Audio WAV could not be decoded\"}"},
	}
	health := []*db.MlRuntimeHealth{{Kind: "transcribe", LastError: "whisper.cpp needs a CUDA runtime (libcuda.so.1)"}}
	if err := VideoProcessing("video", jobs, health, assets).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"Needs attention", "Update failed", "Audio WAV could not be decoded", "Sound events saved", "Whisper needs a CUDA runtime", "Seek thumbnails", "The seek worker could not open the source."} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestCaptionFailureIsNotHiddenByAutomaticCoverage(t *testing.T) {
	assets := GeneratedAssets{CaptionState: "needs_recovery"}
	failed := captionsWorkflow(assets, &db.MlJob{Kind: "transcribe", Status: "failed", LastError: "Audio input could not be opened"})
	if failed.State != "failed" || !strings.Contains(failed.Detail, "Audio input could not be opened") {
		t.Fatalf("coverage replaced failure: %+v", failed)
	}
	if item := captionsWorkflow(assets, nil); item.State != "waiting" || item.StateLabel != "Automatic" {
		t.Fatalf("missing captions should show the automatic queue: %+v", item)
	}
}

func templatesAssets(hasTranscript bool, windows int) GeneratedAssets {
	return GeneratedAssets{HasTranscript: hasTranscript, Windows: windows, SpeakersOn: true, SoundEventsOn: true}
}

func TestAllAssetsQueueNoteQuotesThePreviousFailure(t *testing.T) {
	queuedAt := time.Date(2026, 10, 13, 18, 55, 0, 0, time.UTC)
	failedAt := queuedAt.Add(-time.Minute)
	errText := "exceeded maximum retry attempts"
	seek := "seek"
	note := AllAssetsQueueNote([]*db.IngestJob{
		{Status: "queued", CreatedAt: pgtype.Timestamptz{Time: queuedAt, Valid: true}},
		{Status: "failed", AssetScope: &seek, CreatedAt: pgtype.Timestamptz{Time: failedAt, Valid: true}, LastError: &errText},
		{Status: "failed", CreatedAt: pgtype.Timestamptz{Time: failedAt, Valid: true}, LastError: &errText},
	})
	if note != "All assets are queued. The previous attempt failed: exceeded maximum retry attempts." {
		t.Fatal(note)
	}
	note = AllAssetsQueueNote([]*db.IngestJob{
		{Status: "processing", CreatedAt: pgtype.Timestamptz{Time: queuedAt, Valid: true}},
		{Status: "failed", CreatedAt: pgtype.Timestamptz{Time: failedAt, Valid: true}, LastError: &errText},
	})
	if note != "All assets are regenerating. The previous attempt failed: exceeded maximum retry attempts." {
		t.Fatal(note)
	}
}

func TestMLErrorCopyStripsJSON(t *testing.T) {
	got := mlErrorCopy(`inference runtime unavailable: ollama chat HTTP 500 Internal Server Error: {"error":"llama runner process has terminated: error loading model: llama-server killed"}`)
	if got.Headline != "The context model crashed, often from running out of GPU memory." {
		t.Fatalf("headline=%q", got.Headline)
	}
	if strings.Contains(got.Headline, "{") || strings.Contains(got.Detail, `"error"`) {
		t.Fatalf("json leaked: %+v", got)
	}
	if !strings.Contains(got.Detail, "llama-server killed") {
		t.Fatalf("detail=%q", got.Detail)
	}
	cuda := mlErrorCopy("whisper.cpp needs a CUDA runtime (output=libcuda.so.1: cannot open shared object file)")
	if cuda.Headline != "Whisper needs a CUDA runtime that isn't available." {
		t.Fatalf("cuda headline=%q", cuda.Headline)
	}
	startup := mlErrorCopy(`waiting_model: no smaller context model installed after infrastructure failure (huihui_ai/Qwen3.8-abliterated:27b: inference runtime unavailable: ollama chat HTTP 500 Internal Server Error: timed out waiting for llama-server to start -)`)
	if startup.Headline != "The context model failed to start." {
		t.Fatalf("startup headline=%q", startup.Headline)
	}
	if strings.Contains(startup.Headline, "not installed") {
		t.Fatalf("startup looked like a missing model: %+v", startup)
	}
	refused := mlErrorCopy(`waiting_model: Get "http://127.0.0.1:3005/v1/models": dial tcp 127.0.0.1:3005: connect: connection refused`)
	if refused.Headline != "The model process is still starting." {
		t.Fatalf("refused headline=%q", refused.Headline)
	}
	if strings.Contains(refused.Headline, "not installed") {
		t.Fatalf("a starting process looked missing: %+v", refused)
	}
	vram := mlErrorCopy("waiting_model: free VRAM is below 2048 MB")
	if vram.Headline != "Waiting for free GPU memory." {
		t.Fatalf("vram headline=%q", vram.Headline)
	}
}

func TestDoneMLJobHasNoPauseOrCancel(t *testing.T) {
	jobs := []*db.ListRecentMLJobsRow{
		{Kind: "audio_events", Status: "succeeded", Priority: 40, VideoTitle: "Finished episode"},
		{Kind: "voice_match", Status: "failed", Priority: 40, VideoTitle: "Failed episode"},
		{Kind: "transcribe", Status: "processing", Priority: 10, AllowedActions: []string{"pause", "cancel"}, VideoTitle: "Running episode"},
	}
	var out bytes.Buffer
	if err := MLJobsList(jobs, nil, "", false, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	finished := html[strings.Index(html, "Finished episode"):strings.Index(html, "Failed episode")]
	failed := html[strings.Index(html, "Failed episode"):strings.Index(html, "Running episode")]
	running := html[strings.Index(html, "Running episode"):]
	for _, name := range []string{"Pause", "Cancel", "Resume"} {
		if strings.Contains(finished, ">"+name+"</button>") {
			t.Errorf("done row has %s", name)
		}
		if strings.Contains(failed, ">"+name+"</button>") {
			t.Errorf("failed row has %s", name)
		}
	}
	if !strings.Contains(finished, "done") {
		t.Fatal("done row missing")
	}
	if !strings.Contains(running, ">Pause</button>") || !strings.Contains(running, ">Cancel</button>") {
		t.Fatal("running row lost its actions")
	}
}

func TestMLJobsListShowsFinishedWorkForTheOpenVideo(t *testing.T) {
	open := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	jobs := []*db.ListRecentMLJobsRow{
		{VideoID: open, Kind: "transcribe", Status: "processing", Priority: 10, VideoTitle: "Open episode", Checkpoint: []byte(`{"message":"Captions 39:59–59:59 of 8:05:48"}`)},
		{VideoID: open, Kind: "audio_events", Status: "succeeded", Priority: 40, VideoTitle: "Open episode"},
		{VideoID: open, Kind: "voice_match", Status: "queued", Priority: 460, VideoTitle: "Open episode"},
		{VideoID: other, Kind: "audio_events", Status: "queued", Priority: 420, VideoTitle: "Sweep episode"},
	}
	var out bytes.Buffer
	if err := MLJobsList(jobs, nil, "", false, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"Open episode", "Sound events", "done", "Voice match", "waiting", "Captions"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, "Sweep episode") {
		t.Fatal("sweep video rendered while sweep is off")
	}
}

func TestMLJobStatusLabelUnhealthyQueue(t *testing.T) {
	if got := mlJobStatusLabel("queued", 295, ""); got != "queued" {
		t.Fatalf("got %q", got)
	}
	if got := mlJobStatusLabel("queued", 1, ""); got != "queued" {
		t.Fatalf("healthy queued got %q", got)
	}
	if got := mlJobStatusLabel("waiting_model", 17, "x"); got != "waiting for model" {
		t.Fatalf("got %q", got)
	}
}

func TestMLJobsListShowsSupportedKindsAndPausedJobs(t *testing.T) {
	jobs := []*db.ListRecentMLJobsRow{
		{Kind: "diarize", Status: "paused", Priority: 10, AllowedActions: []string{"resume", "cancel", "retry"}, VideoTitle: "Paused video", Checkpoint: []byte(`{"message":"Listening"}`)},
		{Kind: "transcribe", Status: "queued", Priority: 10, AllowedActions: []string{"pause", "cancel", "priority"}, VideoTitle: "Caption job"},
		{Kind: "refine_boundaries", Status: "retry_wait", Priority: 20, VideoTitle: "Boundary job"},
		{Kind: "clip_judgment", Status: "succeeded", Priority: 30, VideoTitle: "Short job"},
		{Kind: "voice_match", Status: "failed", Priority: 40, VideoTitle: "Voice job"},
		{Kind: "audio_events", Status: "waiting_assets", Priority: 15, VideoTitle: "Sound job"},
		{Kind: "face_index", Status: "queued", Priority: 10, VideoTitle: "Face job"},
		{Kind: "transcribe", Status: "processing", Priority: 200, AllowedActions: []string{"pause", "cancel"}, VideoTitle: "Sweep video"},
		{Kind: "visual_index", Status: "queued", Priority: 10, VideoTitle: "Hidden visual"},
		{Kind: "comment_classify", Status: "queued", Priority: 10, VideoTitle: "Hidden comments"},
		{Kind: "context_windows", Status: "cancelled", Priority: 10, VideoTitle: "Cancelled video"},
		{Kind: "speech_tone", Status: "superseded", Priority: 10, VideoTitle: "Superseded tone"},
	}
	health := []*db.MlRuntimeHealth{
		{Kind: "transcribe"},
		{Kind: "diarize", LastError: "cuda driver mismatch"},
		{Kind: "context_windows", LastError: "weight file not installed"},
		{Kind: "vision"},
		{Kind: "voice_match"},
		{Kind: "audio_events"},
		{Kind: "speech_tone", LastError: "tokenizer exploded"},
	}
	var out bytes.Buffer
	ctx := WithMLGPUUsedMB(context.Background(), 4096)
	if err := MLJobsList(jobs, health, "", false, nil).Render(ctx, &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		"Open", "Sweep", ">Pause</button>", ">Resume</button>", ">Retry</button>", ">Cancel</button>",
		"Release parked", "/api/ml/jobs/release?render=1",
		"Paused video", "Speakers", "paused", "Listening",
		"Caption job", "Captions", "waiting",
		"Boundary job", "Boundaries",
		"Short job", "Clip judgment", "done",
		"Voice job", "Voice match", "failed",
		"Sound job", "Sound events",
		"Face job", "Faces",
		"GPU card · total 4096 MB", "Whisper · ready",
		"Nemotron · cuda driver mismatch",
		"huihui_ai/qwen3.5-abliterated:4b · Not installed",
		"Vision / Faces · ready",
		"Resemblyzer · ready",
		"YAMNet · ready",
		"Sentiment · tokenizer exploded",
		"Toxicity · tokenizer exploded",
		`id="ml-jobs-list"`,
		"/pause?render=1",
		"/resume?render=1",
		"/api/jobs/ml/",
		"/cancel?render=1",
		"/api/ml/jobs/sweep?render=1",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, not := range []string{
		"Sweep video", "Hidden visual", "Hidden comments", "Cancelled video", "Superseded tone",
		"Cancel queue", "All lengths",
		"Face index", "Audio events", "Diarization", "Voice matching",
		">200<",
	} {
		if strings.Contains(html, not) {
			t.Errorf("unexpected %q", not)
		}
	}
	if strings.Contains(html, "YAMNet · loaded ·") || strings.Contains(html, "Resemblyzer · loaded ·") {
		t.Fatal("cpu model shows vram")
	}
	if strings.Contains(html, "Nemotron · Not installed") || strings.Contains(html, "Nemotron · loaded") {
		t.Fatal("nemotron error was replaced")
	}

	out.Reset()
	if err := MLJobsList(jobs, health, "Cancelled 12 jobs.", true, nil).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html = out.String()
	for _, want := range []string{"Sweep video", "running", "Captions", "Open", "Sweep", ">Pause</button>", ">Cancel</button>", "Cancelled 12 jobs."} {
		if !strings.Contains(html, want) {
			t.Errorf("sweep on missing %q", want)
		}
	}
	if strings.Contains(html, "4096") || strings.Contains(html, " MB") || strings.Contains(html, ">200<") {
		t.Fatal("sweep row leaked vram, priority, or parked")
	}
}

func TestMLJobStateWord(t *testing.T) {
	cases := []struct {
		status string
		want   string
	}{
		{"processing", "running"},
		{"queued", "waiting"},
		{"waiting_model", "waiting"},
		{"waiting_assets", "waiting"},
		{"retry_wait", "waiting"},
		{"paused", "paused"},
		{"failed", "failed"},
		{"succeeded", "done"},
	}
	for _, tc := range cases {
		got, ok := mlJobStateWord(tc.status)
		if !ok || got != tc.want {
			t.Fatalf("%s got %q ok=%v", tc.status, got, ok)
		}
	}
	for _, hidden := range []string{"cancelled", "superseded"} {
		if _, ok := mlJobStateWord(hidden); ok {
			t.Fatalf("%s should be hidden", hidden)
		}
	}
}

func TestMLJobHumanNameOmitsRetiredKinds(t *testing.T) {
	for _, kind := range []string{"comment_classify", "visual_index"} {
		if _, ok := mlJobHumanName(kind); ok {
			t.Fatalf("%s should be omitted", kind)
		}
	}
	if got, ok := mlJobHumanName("clip_judgment"); !ok || got != "Clip judgment" {
		t.Fatalf("clip_judgment got %q ok=%v", got, ok)
	}
	if got, ok := mlJobHumanName("face_index"); !ok || got != "Faces" {
		t.Fatalf("face_index got %q ok=%v", got, ok)
	}
}

func TestMLJobSpanUsesCheckpointMessage(t *testing.T) {
	job := &db.ListRecentMLJobsRow{Kind: "transcribe", Checkpoint: []byte(`{"message":"Generating chunk 3/15","chunk":3}`)}
	if got := mlJobSpan(job); got != "Generating chunk 3/15" {
		t.Fatalf("got %q", got)
	}
	job.Checkpoint = []byte(`{"chunk":2,"chunks":8}`)
	if got := mlJobSpan(job); got != "Captions" {
		t.Fatalf("fallback got %q", got)
	}
}

func TestMLQueueClaimsAndWaitStatesAreDescribedAccurately(t *testing.T) {
	if got := mlJobHeadline("visual_index", "queued", 295, ""); got != "Visual index · queued" {
		t.Fatalf("queued job with many claims: %q", got)
	}
	if notice := mlJobNotice("visual_index", "queued", 295, ""); notice.Headline != "" {
		t.Fatalf("claim count alone produced a runtime diagnosis: %+v", notice)
	}
	if got := mlJobHeadline("context_windows", "waiting_model", 295, ""); got != "Context · waiting for model" {
		t.Fatalf("waiting model: %q", got)
	}
	if got := mlJobMatches("audio_events", "retry_wait", nil); !strings.Contains(got, "$mlStatus === \"cooldown\"") || !strings.Contains(got, "$mlLane") {
		t.Fatalf("retry wait filter: %s", got)
	}
	if got := mlJobMatches("diarize", "waiting_assets", nil); !strings.Contains(got, "$mlStatus === \"waiting\"") {
		t.Fatalf("waiting assets filter: %s", got)
	}
	long := int32(28505)
	if got := mlJobLengthLine(&long); !strings.Contains(got, "Long lane") || !strings.Contains(got, "7:55:05") {
		t.Fatalf("length line: %s", got)
	}
	if got := mlJobParkedLine(420, "queued"); !strings.Contains(got, "Parked") {
		t.Fatalf("parked: %s", got)
	}
	if got := mlJobParkedLine(160, "queued"); got != "" {
		t.Fatalf("active job looked parked: %s", got)
	}
}

func TestMLJobProgress(t *testing.T) {
	if got := mlJobProgress(nil); got != "" {
		t.Fatalf("empty: %q", got)
	}
	if got := mlJobProgress([]byte(`{"message":"Generating chunk 3/15 (cues c0120–c0400)","chunk":3,"chunks":15}`)); got != "Generating chunk 3/15 (cues c0120–c0400)" {
		t.Fatalf("got %q", got)
	}
	if got := mlJobProgress([]byte(`{"chunk":2,"chunks":8}`)); got != "Chunk 2/8" {
		t.Fatalf("got %q", got)
	}
}

func TestMLQueueSummary(t *testing.T) {
	got := mlQueueSummary([]*db.CountMLJobsRow{
		{Kind: "context_windows", Status: "queued", N: 12},
		{Kind: "context_windows", Status: "processing", N: 2},
		{Kind: "context_windows", Status: "cancelled", N: 3000},
		{Kind: "visual_index", Status: "paused", N: 9},
		{Kind: "transcribe", Status: "waiting_model", N: 1},
		{Kind: "transcribe", Status: "retry_wait", N: 1},
	})
	if !strings.Contains(got, "12 queued") || !strings.Contains(got, "2 running") || !strings.Contains(got, "3000 cancelled") || !strings.Contains(got, "9 paused") || !strings.Contains(got, "1 cooling down") || !strings.Contains(got, "succeeded") {
		t.Fatalf("summary=%q", got)
	}
	if got := mlCountByKind([]*db.CountMLJobsRow{
		{Kind: "context_windows", Status: "queued", N: 12},
		{Kind: "context_windows", Status: "cancelled", N: 3000},
		{Kind: "context_windows", Status: "succeeded", N: 80},
	}, "context_windows"); got != 12 {
		t.Fatalf("live context count=%d", got)
	}
}

func TestMLJobsListClearNotice(t *testing.T) {
	var out bytes.Buffer
	job := &db.ListRecentMLJobsRow{Kind: "audio_events", Status: "queued", Priority: 40, AllowedActions: []string{"pause", "cancel", "priority"}, VideoTitle: "Open video"}
	err := MLJobsList([]*db.ListRecentMLJobsRow{job}, nil, "Cancelled 12 jobs.", false, nil).Render(context.Background(), &out)
	if err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{"Cancelled 12 jobs.", "Open", "Sweep", "Release parked", ">Pause</button>", ">Cancel</button>", "Sound events", "waiting", "Open video", `id="ml-jobs-list"`} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in %s", want, html)
		}
	}
	for _, not := range []string{"Cancel queue", "All lengths"} {
		if strings.Contains(html, not) {
			t.Errorf("unexpected %q", not)
		}
	}
}

func TestProcessingConsoleRendersLiveQueueAndIngest(t *testing.T) {
	var out bytes.Buffer
	view := ProcessingConsoleView{
		Username: "admin",
		MLJobs: []*db.ListRecentMLJobsRow{
			{Kind: "face_index", Status: "failed", Priority: 100, AllowedActions: []string{"retry"}, VideoTitle: "Episode 1", LastError: "vision sidecar timeout"},
		},
		IngestJobs: []*db.ListActiveIngestActivityRow{
			{Scope: "seek", Status: "processing", Title: "Episode 2", SourceURL: "/videos/abc", Attempts: 1},
		},
	}
	if err := ProcessingConsole(view).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`id="processing-workspace"`,
		`id="processing-overview"`,
		`/admin/processing/live`,
		`/admin/asset-health`,
		`/api/ml/jobs/release?render=1`,
		`id="ml-jobs-search"`,
		`Episode 1`, `Faces`, `>Retry</button>`, `vision sidecar timeout`,
		`id="processing-ingest-list"`, `Episode 2`, `Ingest · seek`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("processing console missing %q", want)
		}
	}
}

func TestProcessingConsoleShowsKPIsCoverageProgressAndSearch(t *testing.T) {
	dur := int32(3600)
	view := ProcessingConsoleView{
		Username:       "admin",
		CaptionSummary: "Archive captions · 80 ready · 10 no speech · 5 in the queue · 3 remaining · 1 paused or stopped · 1 need attention",
		CaptionCounts: map[string]int64{
			"ready": 80, "no_speech": 10, "pending": 5, "missing": 3, "held": 1, "needs_attention": 1,
		},
		ParkedCounts: map[string]int64{"transcribe": 4, "diarize": 2},
		MLJobs: []*db.ListRecentMLJobsRow{
			{
				Kind: "transcribe", Status: "processing", Priority: 10,
				AllowedActions: []string{"pause", "cancel"}, VideoTitle: "Running episode", DurationSeconds: &dur,
				Checkpoint: []byte(`{"message":"Captions 0–1800 of 3600","slice_end":1800}`),
			},
			{Kind: "diarize", Status: "failed", Priority: 20, VideoTitle: "Failed episode", LastError: "diarize timeout"},
		},
	}
	var out bytes.Buffer
	if err := ProcessingConsole(view).Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`id="processing-overview"`,
		"90% covered (100 videos)",
		`role="progressbar"`,
		`aria-valuenow="50"`,
		`width:50%`,
		`id="ml-jobs-search"`,
		"No matching jobs in Open.",
		"Clear filters",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestAdminAssetHealthSortsKeysDeterministically(t *testing.T) {
	row := &AdminAssetErrorRow{
		ID:         "11111111-1111-1111-1111-111111111111",
		Title:      "Test video",
		ErrorCount: 2,
		Errors:     map[string]string{"waveform": "wav err", "preview": "prev err"},
		AssetsBooleans: map[string]bool{
			"waveform": false, "preview": false, "thumbnail": true,
		},
	}
	var out bytes.Buffer
	if err := AdminAssetHealthPanel(1, []*AdminAssetErrorRow{row}, "", "").Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	if strings.Index(html, ">preview<") > strings.Index(html, ">waveform<") {
		t.Fatal("asset error keys were not sorted deterministically")
	}
	if !strings.Contains(html, `href="/admin/processing"`) {
		t.Fatal("missing Processing console link on Asset Health panel")
	}
}

func TestRegenSignalsIncludesAllWorkflowSignals(t *testing.T) {
	raw := regenSignals(VideoDetail{ID: "vid-1"})
	for _, sig := range []string{
		"wfCaptions", "wfContext", "wfSpeakers", "wfVoiceMatch",
		"wfBoundaries", "wfClipJudgment", "wfEvents", "wfFaces",
		"wfCommentTone", "wfSpeechTone",
	} {
		if !strings.Contains(raw, `"`+sig+`"`) {
			t.Errorf("regenSignals missing %q", sig)
		}
	}
}
