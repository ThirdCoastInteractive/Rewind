package content

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/starfederation/datastar-go/datastar"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/exportq"
)

func TestExportsLivePatchesCountersAndProgressOnly(t *testing.T) {
	totals := exportq.Totals{
		"exports": {"queued": 4, "processing": 1, "ready": 9, "error": 1},
		"frames":  {"queued": 2},
	}
	first := exportsLiveCounters("exports", totals, 1)
	for id := range first {
		if !strings.HasPrefix(id, "exports-count-") {
			t.Fatalf("counter id %s is not a count", id)
		}
	}
	if first["exports-count-lane-exports"] != 5 || first["exports-count-tab-processing"] != 5 || first["exports-count-tab-ready"] != 10 || first["exports-count-frames"] != 2 {
		t.Fatalf("counts = %#v", first)
	}
	nextTotals := exportq.Totals{
		"exports": {"queued": 4, "processing": 1, "ready": 10, "error": 1},
		"frames":  {"queued": 2},
	}
	patches := exportsCounterPatches(first, exportsLiveCounters("exports", nextTotals, 1))
	if len(patches) != 2 || patches["exports-count-tab-ready"] != 11 || patches["exports-count-section-ready"] != 10 {
		t.Fatalf("patches = %#v", patches)
	}
	started := time.Date(2026, 10, 16, 20, 0, 0, 0, time.UTC)
	job := exportq.Job{ID: "abc", Title: "keep the row", Status: "processing", Stage: "rendering", Progress: 40, StartedAt: &started}
	key := exportsProgressKey(job, started.Add(5*time.Second))
	job.Title = "renamed"
	if exportsProgressKey(job, started.Add(5*time.Second)) != key {
		t.Fatal("title changed the progress key")
	}
	if exportsProgressKey(job, started.Add(6*time.Second)) == key {
		t.Fatal("elapsed second did not change the progress key")
	}
	job.Progress = 41
	if exportsProgressKey(job, started.Add(6*time.Second)) == exportsProgressKey(exportq.Job{Stage: "rendering", Progress: 40, StartedAt: &started}, started.Add(6*time.Second)) {
		t.Fatal("progress did not change the key")
	}
}

func TestExportsShellPaintsRegionsBeforeLaterDiffs(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest("GET", "/exports/stream", nil)
	sse := datastar.NewSSE(recorder, request)
	started := time.Date(2026, 10, 16, 20, 0, 0, 0, time.UTC)
	job := exportq.Job{ID: "job1", Title: "clip", Status: "queued", ProjectTitle: "Show", CreatedAt: started}
	project := "project-1"
	job.ProjectID = &project
	live := exportq.LiveSnapshot{
		Paused:      true,
		Concurrency: 1,
		Totals:      exportq.Totals{"exports": {"queued": 1}},
		Jobs:        []exportq.Job{job},
		MaxEventID:  4,
	}
	st := exportsLivePatchState{}
	view := templates.ExportsQueueView{Lane: "exports", Status: "all"}
	if !exportsAwaitingShell(&st) {
		t.Fatal("empty document should paint from the shell")
	}
	if err := applyExportsLivePatch(sse, &st, view, live, []exportq.Event{{Detail: "paused=true", At: started, Author: exportq.Author{Name: "Ada"}}}, true); err != nil {
		t.Fatal(err)
	}
	body := recorder.Body.String()
	for _, want := range []string{"#exports-queued", "clip", "#exports-worker-toggle", "Resume worker", "exportsRenderedState"} {
		if !strings.Contains(body, want) {
			t.Errorf("shell patch missing %q", want)
		}
	}
	if strings.Contains(body, "Loading queue") {
		t.Fatal("shell patch left the loading placeholder in place")
	}
	if exportsAwaitingShell(&st) {
		t.Fatal("shell patch did not store a baseline")
	}
	recorder.Body.Reset()
	if err := applyExportsLivePatch(sse, &st, view, live, nil, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(recorder.Body.String(), "#exports-queued") {
		t.Fatalf("unchanged queue was patched again: %s", recorder.Body.String())
	}
}

func TestExportsStreamHeartbeatIsNotASnapshotTick(t *testing.T) {
	if exportsStreamHeartbeat < 20*time.Second {
		t.Fatalf("heartbeat = %s, want at least 20s", exportsStreamHeartbeat)
	}
	if exportsNotifyDebounce < 250*time.Millisecond {
		t.Fatalf("debounce = %s, want at least 250ms", exportsNotifyDebounce)
	}
}

func TestQuietExportsStreamDoesNotRebuildSnapshot(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := make(chan struct{})
	beats := make(chan time.Time)
	var mu sync.Mutex
	calls, beatsN := 0, 0
	done := make(chan error, 1)
	go func() {
		done <- streamExportsLive(ctx, wake, beats, func() error {
			mu.Lock()
			calls++
			mu.Unlock()
			return nil
		}, func() error {
			mu.Lock()
			beatsN++
			mu.Unlock()
			return nil
		})
	}()
	await := func(wantCalls, wantBeats int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			gotC, gotB := calls, beatsN
			mu.Unlock()
			if gotC == wantCalls && gotB >= wantBeats {
				return
			}
			if gotC > wantCalls {
				t.Fatalf("snapshot calls = %d, want %d", gotC, wantCalls)
			}
			time.Sleep(5 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("timed out calls=%d beats=%d want calls=%d beats>=%d", calls, beatsN, wantCalls, wantBeats)
	}
	await(1, 0)
	beats <- time.Now()
	beats <- time.Now()
	await(1, 2)
	time.Sleep(exportsNotifyDebounce + 40*time.Millisecond)
	await(1, 2)
	wake <- struct{}{}
	beats <- time.Now()
	mu.Lock()
	mid := calls
	mu.Unlock()
	if mid != 1 {
		t.Fatalf("notification rebuilt the snapshot before debounce: calls=%d", mid)
	}
	await(2, 3)
	time.Sleep(exportsNotifyDebounce + 40*time.Millisecond)
	mu.Lock()
	finalCalls := calls
	mu.Unlock()
	if finalCalls != 2 {
		t.Fatalf("one notification rebuilt the snapshot %d times after the connect read", finalCalls-1)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not stop")
	}
}

func TestExportsNotifyMovesJobOutOfProcessing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := make(chan struct{})
	beats := make(chan time.Time)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest("GET", "/exports/stream", nil).WithContext(ctx)
	sse := datastar.NewSSE(recorder, request)
	started := time.Date(2026, 10, 16, 20, 0, 0, 0, time.UTC)
	processing := exportq.Job{ID: "job1", Title: "clip", Status: "processing", Stage: "encode", Progress: 10, StartedAt: &started, CreatedAt: started}
	ready := processing
	ready.Status = "ready"
	ready.Progress = 100
	ready.Stage = "done"
	processingLive := exportq.LiveSnapshot{
		Totals:        exportq.Totals{"exports": {"processing": 1}},
		Jobs:          []exportq.Job{processing},
		Processing:    []exportq.Job{processing},
		ProcessingIDs: []string{processing.ID},
		Concurrency:   2,
	}
	readyLive := exportq.LiveSnapshot{
		Totals:      exportq.Totals{"exports": {"ready": 1}},
		Jobs:        []exportq.Job{ready},
		Concurrency: 2,
	}
	st := exportsLivePatchState{signals: exportsSignals{
		RenderedState:    map[string]string{processing.ID: exportq.JobProgressKey(processing)},
		RenderedStatuses: map[string]string{processing.ID: "processing"},
		RenderedOrder: map[string][]string{
			"processing": {processing.ID}, "queued": {}, "ready": {}, "error": {}, "cancelled": {},
		},
	}}
	view := templates.ExportsQueueView{Lane: "exports", Status: "all"}
	var mu sync.Mutex
	calls := 0
	done := make(chan error, 1)
	go func() {
		done <- streamExportsLive(ctx, wake, beats, func() error {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			live := processingLive
			if n > 1 {
				live = readyLive
			}
			return applyExportsLivePatch(sse, &st, view, live, nil, false)
		}, func() error { return nil })
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := calls
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	beats <- time.Now()
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	if calls != 1 {
		mu.Unlock()
		t.Fatalf("heartbeat read the queue, calls=%d", calls)
	}
	mu.Unlock()
	wake <- struct{}{}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := calls
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	if calls != 2 {
		mu.Unlock()
		t.Fatalf("notification calls=%d, want 2", calls)
	}
	mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not stop")
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "mode remove") || !strings.Contains(body, "#job-job1") {
		t.Fatalf("finished job was not removed from its old section: %s", body)
	}
	if strings.Contains(body, "#exports-done") {
		t.Fatalf("queue board painted the history done list: %s", body)
	}
	if !strings.Contains(body, "#exports-count-tab-ready") {
		t.Fatalf("ready count was not patched: %s", body)
	}
	if !strings.Contains(body, "#exports-processing") {
		t.Fatalf("processing section was not refreshed: %s", body)
	}
	if !strings.Contains(body, "#exports-worker-toggle") || !strings.Contains(body, "#exports-worker-status") || strings.Contains(body, "#exports-slots") {
		t.Fatalf("worker chrome was not refreshed: %s", body)
	}
	if strings.Contains(body, "exports-count-") && !strings.Contains(body, "mode remove") {
		t.Fatal("counter-only patch")
	}
}

func TestExportsStreamCancelSkipsSnapshot(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	err := streamExportsLive(ctx, nil, nil, func() error {
		calls++
		return nil
	}, func() error {
		t.Fatal("heartbeat on a cancelled stream")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("calls = %d, want 0", calls)
	}
}
