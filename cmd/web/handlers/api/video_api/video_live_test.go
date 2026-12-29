package video_api

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/events"
)

func TestVideoLiveHubWakesWithoutListen(t *testing.T) {
	var hub events.Hub
	contextWake, jobsWake, playableWake, stop := subscribeVideoLive(&hub)
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var contexts, jobs, keepalives int
	heartbeat := make(chan time.Time)
	done := make(chan error, 1)
	go func() {
		done <- runVideoLiveWithPlayableDebounced(ctx, contextWake, jobsWake, playableWake, heartbeat, 0,
			func() error { contexts++; return nil },
			func() error { jobs++; return nil },
			func() error { return nil },
			func() error { keepalives++; return nil },
		)
	}()
	waitLive(t, func() bool { return contexts == 1 && jobs == 1 })

	hub.Notify("visual_changed")
	hub.Notify("context_windows_changed")
	waitLive(t, func() bool { return contexts == 2 })
	if jobs != 1 {
		t.Fatalf("context event refreshed jobs: %d", jobs)
	}
	hub.Notify("ml_jobs")
	waitLive(t, func() bool { return jobs == 2 })
	if contexts != 2 {
		t.Fatalf("ml job event refreshed context: %d", contexts)
	}
	hub.Notify("jobs_ui")
	waitLive(t, func() bool { return jobs == 3 })
	hub.Notify("download_jobs")
	waitLive(t, func() bool { return jobs == 4 })
	if contexts != 2 {
		t.Fatalf("job events refreshed context: %d", contexts)
	}
	heartbeat <- time.Now()
	waitLive(t, func() bool { return keepalives == 1 })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestVideoLiveCoalescesJobWakeups(t *testing.T) {
	var hub events.Hub
	contextWake, jobsWake, playableWake, stop := subscribeVideoLive(&hub)
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var jobs atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- runVideoLiveWithPlayableDebounced(ctx, contextWake, jobsWake, playableWake, nil, 60*time.Millisecond,
			func() error { return nil },
			func() error { jobs.Add(1); return nil },
			func() error { return nil },
			func() error { return nil },
		)
	}()
	waitLive(t, func() bool { return jobs.Load() == 1 })
	for range 8 {
		hub.Notify("ml_jobs")
		time.Sleep(5 * time.Millisecond)
	}
	waitLive(t, func() bool { return jobs.Load() == 2 })
	time.Sleep(25 * time.Millisecond)
	if got := jobs.Load(); got != 2 {
		t.Fatalf("burst caused %d job refreshes, want 2 including initial", got)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestVideoLivePlayableWakeRefreshesOnlyPlayableState(t *testing.T) {
	var hub events.Hub
	contextWake, jobsWake, playableWake, stop := subscribeVideoLive(&hub)
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var contexts, jobs, playable int
	done := make(chan error, 1)
	go func() {
		done <- runVideoLiveWithPlayable(ctx, contextWake, jobsWake, playableWake, nil,
			func() error { contexts++; return nil },
			func() error { jobs++; return nil },
			func() error { playable++; return nil },
			func() error { return nil },
		)
	}()
	waitLive(t, func() bool { return contexts == 1 && jobs == 1 && playable == 1 })
	hub.Notify("video_playable")
	waitLive(t, func() bool { return playable == 2 })
	if contexts != 1 || jobs != 1 {
		t.Fatalf("playable event refreshed unrelated views: contexts=%d jobs=%d", contexts, jobs)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestVideoLiveRefreshErrorStopsAndClosedClientDoesNot(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	contextWake := make(chan struct{}, 1)
	jobsWake := make(chan struct{}, 1)
	boom := errors.New("database")
	err := runVideoLive(ctx, contextWake, jobsWake, nil, func() error { return boom }, func() error { return nil }, func() error { return nil })
	if !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
	cancel()
	contextWake <- struct{}{}
	if err = runVideoLive(ctx, contextWake, jobsWake, nil, func() error { return boom }, func() error { return nil }, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func waitLive(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ready() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for live refresh")
}
