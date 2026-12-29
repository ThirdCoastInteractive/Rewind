package job_api

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"thirdcoast.systems/rewind/internal/events"
)

func TestJobsSnapshotHubSharesReadsAndNotifications(t *testing.T) {
	eventsHub := &events.Hub{}
	var loads atomic.Int32
	hub := newJobsSnapshotHub(eventsHub, func(context.Context) (*jobsSnapshot, error) {
		n := loads.Add(1)
		return &jobsSnapshot{settings: map[string]any{"generation": n}}, nil
	})
	const count = 18
	subs := make([]<-chan jobsSnapshotResult, count)
	stops := make([]func(), count)
	for i := range subs {
		ch, stop, err := hub.Subscribe(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		subs[i], stops[i] = ch, stop
	}
	defer func() {
		for _, stop := range stops {
			stop()
		}
	}()
	for i, ch := range subs {
		if got := receiveJobsSnapshot(t, ch); got.err != nil || got.snapshot.settings["generation"] != int32(1) {
			t.Fatalf("initial subscriber %d result = %#v", i, got)
		}
	}
	if got := loads.Load(); got != 1 {
		t.Fatalf("initial loads = %d, want 1", got)
	}
	eventsHub.Notify("jobs_ui")
	waitForJobsLoads(t, &loads, 2)
	for i, ch := range subs {
		got := receiveJobsSnapshot(t, ch)
		if got.err != nil || got.snapshot.settings["generation"] != int32(2) {
			t.Fatalf("updated subscriber %d result = %#v", i, got)
		}
	}
	if got := loads.Load(); got != 2 {
		t.Fatalf("loads after notification = %d, want 2", got)
	}
}

func TestJobsSnapshotHubUnsubscribingOneReaderKeepsOthers(t *testing.T) {
	eventsHub := &events.Hub{}
	var loads atomic.Int32
	hub := newJobsSnapshotHub(eventsHub, func(context.Context) (*jobsSnapshot, error) {
		return &jobsSnapshot{settings: map[string]any{"n": loads.Add(1)}}, nil
	})
	first, stopFirst, err := hub.Subscribe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, stopSecond, err := hub.Subscribe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stopSecond()
	receiveJobsSnapshot(t, first)
	receiveJobsSnapshot(t, second)
	stopFirst()
	eventsHub.Notify("jobs_ui")
	waitForJobsLoads(t, &loads, 2)
	if got := receiveJobsSnapshot(t, second); got.err != nil {
		t.Fatal(got.err)
	}
}

func TestJobsSnapshotHubLastUnsubscribeCancelsLoad(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	hub := newJobsSnapshotHub(&events.Hub{}, func(ctx context.Context) (*jobsSnapshot, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	})
	_, stop, err := hub.Subscribe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	<-started
	stop()
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("last unsubscribe did not cancel the loader")
	}
}

func TestJobsSnapshotHubDoesNotPublishOldRunResultToNewSubscriber(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var loads atomic.Int32
	hub := newJobsSnapshotHub(&events.Hub{}, func(ctx context.Context) (*jobsSnapshot, error) {
		n := loads.Add(1)
		if n == 1 {
			close(firstStarted)
			<-releaseFirst
		}
		return &jobsSnapshot{settings: map[string]any{"generation": n}}, nil
	})
	oldSub, stopOld, err := hub.Subscribe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	<-firstStarted
	stopOld()
	newSub, stopNew, err := hub.Subscribe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stopNew()
	got := receiveJobsSnapshot(t, newSub)
	if got.err != nil || got.snapshot.settings["generation"] != int32(2) {
		t.Fatalf("new run result = %#v", got)
	}
	close(releaseFirst)
	select {
	case got := <-newSub:
		if got.snapshot != nil && got.snapshot.settings["generation"] == int32(1) {
			t.Fatal("old run result reached new subscriber")
		}
	case <-time.After(75 * time.Millisecond):
	}
	_ = oldSub
}

func TestJobsSnapshotHubLoadErrorReachesSubscribersAndCanRetry(t *testing.T) {
	var loads atomic.Int32
	hub := newJobsSnapshotHub(&events.Hub{}, func(context.Context) (*jobsSnapshot, error) {
		if loads.Add(1) == 1 {
			return nil, errors.New("temporary read failure")
		}
		return &jobsSnapshot{settings: map[string]any{"ok": true}}, nil
	})
	failed, stopFailed, err := hub.Subscribe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result := receiveJobsSnapshot(t, failed); result.err == nil {
		t.Fatal("initial loader failure was not delivered")
	}
	stopFailed()
	retry, stopRetry, err := hub.Subscribe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stopRetry()
	if result := receiveJobsSnapshot(t, retry); result.err != nil || result.snapshot.settings["ok"] != true {
		t.Fatalf("retry result = %#v", result)
	}
}

func receiveJobsSnapshot(t *testing.T, ch <-chan jobsSnapshotResult) jobsSnapshotResult {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for jobs snapshot")
		return jobsSnapshotResult{}
	}
}

func waitForJobsLoads(t *testing.T, loads *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if loads.Load() >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("loader calls = %d, want at least %d", loads.Load(), want)
}
