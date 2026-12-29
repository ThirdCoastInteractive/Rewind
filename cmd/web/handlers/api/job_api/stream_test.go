package job_api

import (
	"context"
	"sync"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/events"
)

func TestJobStreamIntervals(t *testing.T) {
	if jobStreamHeartbeat < 20*time.Second {
		t.Fatalf("heartbeat = %s, want at least 20s", jobStreamHeartbeat)
	}
	if jobPageNotifyDebounce < 250*time.Millisecond {
		t.Fatalf("debounce = %s, want at least 250ms", jobPageNotifyDebounce)
	}
}

func TestUnchangedFragmentIsNotPatched(t *testing.T) {
	last := map[string]string{}
	n := 0
	patch := func(string) error {
		n++
		return nil
	}
	if err := patchIfChanged(last, "downloads", "<div id=\"jobs-list\"></div>", patch); err != nil {
		t.Fatal(err)
	}
	if err := patchIfChanged(last, "downloads", "<div id=\"jobs-list\"></div>", patch); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("patches = %d, want 1", n)
	}
	if err := patchIfChanged(last, "summary", "<div id=\"jobs-summary\"></div>", patch); err != nil {
		t.Fatal(err)
	}
	if err := patchIfChanged(last, "downloads", "<div id=\"jobs-list\">changed</div>", patch); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("patches = %d, want 3", n)
	}
}

func TestJobStreamCancelSkipsList(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	err := streamOnNotify(ctx, nil, nil, 0, func() error {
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
		t.Fatalf("list calls = %d, want 0", calls)
	}
}

func TestQuietDownloadStreamDoesNotListAgain(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := make(chan struct{}, 1)
	beats := make(chan time.Time)
	var mu sync.Mutex
	calls, beatsN := 0, 0
	done := make(chan error, 1)
	go func() {
		done <- streamOnNotify(ctx, wake, beats, 0, func() error {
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
	awaitJobStream(t, &mu, &calls, &beatsN, 1, 0)
	beats <- time.Now()
	beats <- time.Now()
	awaitJobStream(t, &mu, &calls, &beatsN, 1, 2)
	time.Sleep(50 * time.Millisecond)
	awaitJobStream(t, &mu, &calls, &beatsN, 1, 2)
	wake <- struct{}{}
	awaitJobStream(t, &mu, &calls, &beatsN, 2, 2)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	finalCalls := calls
	mu.Unlock()
	if finalCalls != 2 {
		t.Fatalf("one notification listed %d times after the connect read", finalCalls-1)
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

func TestQuietJobsPageDoesNotListAgain(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := make(chan struct{}, 4)
	beats := make(chan time.Time)
	var mu sync.Mutex
	calls, beatsN := 0, 0
	done := make(chan error, 1)
	go func() {
		done <- streamOnNotify(ctx, wake, beats, jobPageNotifyDebounce, func() error {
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
	awaitJobStream(t, &mu, &calls, &beatsN, 1, 0)
	beats <- time.Now()
	beats <- time.Now()
	awaitJobStream(t, &mu, &calls, &beatsN, 1, 2)
	time.Sleep(jobPageNotifyDebounce + 40*time.Millisecond)
	awaitJobStream(t, &mu, &calls, &beatsN, 1, 2)
	wake <- struct{}{}
	wake <- struct{}{}
	beats <- time.Now()
	mu.Lock()
	mid := calls
	mu.Unlock()
	if mid != 1 {
		t.Fatalf("notification listed before debounce: calls=%d", mid)
	}
	awaitJobStream(t, &mu, &calls, &beatsN, 2, 3)
	time.Sleep(jobPageNotifyDebounce + 40*time.Millisecond)
	mu.Lock()
	finalCalls := calls
	mu.Unlock()
	if finalCalls != 2 {
		t.Fatalf("one notification burst listed %d times after the connect read", finalCalls-1)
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

func TestDownloadJobNotificationListsOnce(t *testing.T) {
	wake, stop := events.Default.Subscribe("download_jobs", "jobs_ui")
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	beats := make(chan time.Time)
	var mu sync.Mutex
	calls, beatsN := 0, 0
	done := make(chan error, 1)
	go func() {
		done <- streamOnNotify(ctx, wake, beats, 0, func() error {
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
	awaitJobStream(t, &mu, &calls, &beatsN, 1, 0)
	beats <- time.Now()
	awaitJobStream(t, &mu, &calls, &beatsN, 1, 1)
	events.Default.Notify("ml_jobs")
	time.Sleep(40 * time.Millisecond)
	mu.Lock()
	if calls != 1 {
		mu.Unlock()
		t.Fatalf("unrelated notification listed: calls=%d", calls)
	}
	mu.Unlock()
	events.Default.Notify("download_jobs")
	awaitJobStream(t, &mu, &calls, &beatsN, 2, 1)
	events.Default.Notify("jobs_ui")
	awaitJobStream(t, &mu, &calls, &beatsN, 3, 1)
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

func awaitJobStream(t *testing.T, mu *sync.Mutex, calls, beats *int, wantCalls, wantBeats int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		gotC, gotB := *calls, *beats
		mu.Unlock()
		if gotC == wantCalls && gotB >= wantBeats {
			return
		}
		if gotC > wantCalls {
			t.Fatalf("list calls = %d, want %d", gotC, wantCalls)
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Fatalf("timed out list=%d beats=%d want list=%d beats>=%d", *calls, *beats, wantCalls, wantBeats)
}
