package video_api

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
)

func TestTranscriptProgressUsesCoverageUnionAndCheckpointRuntime(t *testing.T) {
	duration := int32(100)
	partial := buildLiveTranscriptProgress(&duration, &db.VideoTranscript{Coverage: []byte(`[[60,100],[0,20]]`)}, []byte(`{"slices_done":29,"slices_total":34,"device":"cuda","rtf":11.4}`))
	if partial.Percent == nil || *partial.Percent != 60 || partial.CoveredLabel != "1:00" || partial.DurationLabel != "1:40" {
		t.Fatalf("union coverage display = %#v", partial)
	}
	if partial.SlicesDone != 29 || partial.SlicesTotal != 34 || partial.Device != "cuda" || partial.RTF != 11.4 || partial.ETA != "about 1 min left" {
		t.Fatalf("checkpoint display = %#v", partial)
	}

	full := buildLiveTranscriptProgress(&duration, &db.VideoTranscript{Coverage: []byte(`[[50,100],[0,50]]`)}, []byte(`{"slices_done":30,"slices_total":34,"device":"cuda","rtf":11.4}`))
	if full.Active || full.Percent == nil || *full.Percent != 100 {
		t.Fatalf("full stored coverage must hide stale in-progress checkpoint: %#v", full)
	}
}

func TestLegacyTranscriptProgressUsesCueSpanForEmptyCoverage(t *testing.T) {
	duration := int32(1000)
	row := &db.VideoTranscript{
		Text:     "sparse old transcript",
		Cues:     []byte(`[{"start":0,"end":8,"text":"start"},{"start":900,"end":905,"text":"sparse tail"}]`),
		Coverage: []byte(`[]`),
	}
	progress := buildLiveTranscriptProgress(&duration, row, nil)
	if !progress.Active || progress.Percent == nil || *progress.Percent != 1 || progress.CoveredLabel != "0:13" {
		t.Fatalf("sparse legacy transcript was marked complete: %#v", progress)
	}
}

func TestTranscriptFinishedJobHidesPartialProgress(t *testing.T) {
	duration := int32(100)
	row := &db.VideoTranscript{Coverage: []byte(`[[0,40]]`)}
	view := liveTranscriptProgress(&duration, row, []*db.MlJob{{Kind: "transcribe", Status: "succeeded", Checkpoint: []byte(`{"slices_done":1,"slices_total":2}`)}})
	if view.Active {
		t.Fatalf("finished job still shows progress: %#v", view)
	}
	view = liveTranscriptProgress(&duration, row, []*db.MlJob{{Kind: "transcribe", Status: "processing"}})
	if !view.Active {
		t.Fatalf("processing job did not show progress: %#v", view)
	}
}

func TestTranscriptNotifyProducesDatastarElementPatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var hub transcriptNotifyHub
	wake, unsubscribe := hub.subscribe("video")
	defer unsubscribe()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest("GET", "/", nil).WithContext(ctx)
	sse := datastar.NewSSE(recorder, request)
	patched := make(chan error, 2)
	step := 0
	send := func() (bool, error) {
		step++
		progress := templates.TranscriptProgress(templates.TranscriptProgressView{
			Active: true, CoveredLabel: []string{"0:00", "0:30"}[step-1], DurationLabel: "1:40", Percent: []*int{intPtr(0), intPtr(30)}[step-1],
		})
		err := sse.PatchElementTempl(progress)
		patched <- err
		return true, err
	}
	done := make(chan error, 1)
	go func() { done <- streamTranscriptProgress(ctx, wake, send, nil) }()
	if err := <-patched; err != nil {
		t.Fatal(err)
	}
	hub.wake("video", false)
	select {
	case err := <-patched:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("notification did not produce a patch")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("progress stream did not stop after cancellation")
	}
	body := recorder.Body.String()
	if strings.Count(body, "transcript-live-progress") < 2 || !strings.Contains(body, "0:30") {
		t.Fatalf("Datastar stream did not contain both patches: %s", body)
	}
}

func intPtr(value int) *int { return &value }

func TestStreamTranscriptProgressInactiveSendsOnce(t *testing.T) {
	wake := make(chan struct{})
	sends := 0
	done := make(chan error, 1)
	go func() {
		done <- streamTranscriptProgress(context.Background(), wake, func() (bool, error) {
			sends++
			return false, nil
		}, func() error {
			t.Error("inactive stream pinged")
			return nil
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("inactive transcript held the stream open")
	}
	if sends != 1 {
		t.Fatalf("sends = %d, want 1", sends)
	}
}

func TestStreamTranscriptProgressCancelledContextDoesNotSend(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	wake := make(chan struct{}, 1)
	wake <- struct{}{}
	sends := 0
	err := streamTranscriptProgress(ctx, wake, func() (bool, error) {
		sends++
		return true, nil
	}, func() error {
		t.Error("ping after cancel")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if sends != 0 {
		t.Fatalf("sends = %d, want 0", sends)
	}
}

func TestStreamTranscriptProgressDoesNotSendAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	wake := make(chan struct{}, 1)
	sends := 0
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- streamTranscriptProgress(ctx, wake, func() (bool, error) {
			sends++
			if sends == 1 {
				close(started)
			}
			return true, nil
		}, nil)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("stream did not send the first snapshot")
	}
	cancel()
	wake <- struct{}{}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("stream did not return after cancel")
	}
	if sends != 1 {
		t.Fatalf("sends = %d, want 1", sends)
	}
}

func TestWriteTranscriptProgressPingFlushesComment(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := writeTranscriptProgressPing(rec); err != nil {
		t.Fatal(err)
	}
	if rec.Body.String() != ": ping\n\n" {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if !rec.Flushed {
		t.Fatal("ping was not flushed")
	}
}

func TestNewestTranscribeCheckpoint(t *testing.T) {
	jobs := []*db.MlJob{
		{Kind: "diarize", Checkpoint: []byte(`{"slice_end":1}`)},
		{Kind: "transcribe", Checkpoint: []byte(`{"slice_end":9,"message":"new"}`)},
		{Kind: "transcribe", Checkpoint: []byte(`{"slice_end":3,"message":"old"}`)},
	}
	if got := string(newestTranscribeCheckpoint(jobs)); got != `{"slice_end":9,"message":"new"}` {
		t.Fatalf("checkpoint = %s", got)
	}
	if newestTranscribeCheckpoint(nil) != nil {
		t.Fatal("expected no checkpoint")
	}
}

func TestTranscriptProgressRouteAndMarkup(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Join(filepath.Dir(file), "..", "..", "..")
	server, err := os.ReadFile(filepath.Join(root, "internal", "web", "server.go"))
	if err != nil {
		t.Fatal(err)
	}
	const render = `apiGroup.GET("/videos/:id/transcript/render", video_api.HandleTranscriptRender(s.sessionManager, s.dbc))`
	const progressRoute = `apiGroup.GET("/videos/:id/transcript/progress", video_api.HandleTranscriptProgress(s.sessionManager, s.dbc))`
	src := string(server)
	if !strings.Contains(src, render) || !strings.Contains(src, progressRoute) || strings.Contains(src, "/transcript/events") {
		t.Fatal("transcript should use the render route and one Datastar progress route")
	}

	body, err := os.ReadFile(filepath.Join(root, "templates", "video_detail.templ"))
	if err != nil {
		t.Fatal(err)
	}
	panelSrc := string(body)
	const start = `data-show="$videoPanelTab == 'transcript'"`
	const end = `data-show="$videoPanelTab == 'audio'"`
	from := strings.Index(panelSrc, start)
	if from < 0 {
		t.Fatal("transcript panel marker missing")
	}
	rest := panelSrc[from+len(start):]
	to := strings.Index(rest, end)
	if to < 0 {
		t.Fatal("audio panel marker missing after transcript panel")
	}
	panel := rest[:to]
	if strings.Count(panel, "@TranscriptProgress") != 1 || strings.Count(panel, "data-transcript-progress") != 0 || !strings.Contains(panel, "/transcript/progress") {
		t.Fatalf("expected one server-rendered progress region: %s", panel)
	}
	if strings.Contains(panel, "coveredLabel") {
		t.Fatal("coverage label must not be duplicated above the cue list")
	}
	if !strings.Contains(panel, "Loading…") || !strings.Contains(panel, "/transcript/index") {
		t.Fatal("transcript panel must retain its deferred index shell")
	}
}

func TestTranscriptNotifyWakeIsVideoScoped(t *testing.T) {
	var hub transcriptNotifyHub
	first, unsubFirst := hub.subscribe(pgtype.UUID{Bytes: [16]byte{1}, Valid: true}.String())
	defer unsubFirst()
	second, unsubSecond := hub.subscribe("other")
	defer unsubSecond()
	hub.wake(pgtype.UUID{Bytes: [16]byte{1}, Valid: true}.String(), false)
	select {
	case <-first:
	default:
		t.Fatal("matching video was not notified")
	}
	select {
	case <-second:
		t.Fatal("different video received notification")
	default:
	}
}
