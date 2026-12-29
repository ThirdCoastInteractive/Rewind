package job_api

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"thirdcoast.systems/rewind/cmd/web/templates"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/events"
	"thirdcoast.systems/rewind/internal/runtimecfg"
)

type jobsSnapshot struct {
	jobs         []*db.ListRecentDownloadJobsRow
	ml           []*db.ListRecentMLJobsRow
	health       []*db.MlRuntimeHealth
	parkedCounts map[string]int64
	settings     runtimecfg.Snapshot
	gpuMB        int
	hasGPU       bool
}

func (s *jobsSnapshot) renderContext(ctx context.Context) context.Context {
	ctx = runtimecfg.WithSnapshot(ctx, s.settings)
	if s.hasGPU {
		ctx = templates.WithMLGPUUsedMB(ctx, s.gpuMB)
	}
	return ctx
}

type jobsSnapshotResult struct {
	snapshot *jobsSnapshot
	err      error
}
type jobsSnapshotLoader func(context.Context) (*jobsSnapshot, error)
type jobsSnapshotRun struct {
	ctx        context.Context
	cancel     context.CancelFunc
	wake       <-chan struct{}
	stopEvents func()
	subs       map[chan jobsSnapshotResult]struct{}
	latest     *jobsSnapshot
	ready      bool
	started    bool
}

type jobsSnapshotHub struct {
	mu      sync.Mutex
	events  *events.Hub
	load    jobsSnapshotLoader
	current *jobsSnapshotRun
}

func newJobsSnapshotHub(eventHub *events.Hub, load jobsSnapshotLoader) *jobsSnapshotHub {
	return &jobsSnapshotHub{events: eventHub, load: load}
}

func loadJobsSnapshot(ctx context.Context, dbc *db.DatabaseConnection) (*jobsSnapshot, error) {
	g, loadCtx := errgroup.WithContext(ctx)
	g.SetLimit(3)
	var (
		jobs         []*db.ListRecentDownloadJobsRow
		ml           []*db.ListRecentMLJobsRow
		health       []*db.MlRuntimeHealth
		parkedCounts map[string]int64
		settings     runtimecfg.Snapshot
		mb           int
		hasGPU       bool
	)
	g.Go(func() error {
		var err error
		jobs, err = dbc.Queries(loadCtx).ListRecentDownloadJobs(loadCtx)
		return err
	})
	g.Go(func() error {
		var err error
		ml, err = dbc.Queries(loadCtx).ListMLJobsForPage(loadCtx)
		return err
	})
	g.Go(func() error {
		var err error
		health, err = dbc.Queries(loadCtx).ListMLRuntimeHealth(loadCtx)
		return err
	})
	g.Go(func() error {
		var err error
		parkedCounts, err = dbc.Queries(loadCtx).ListParkedMLJobCounts(loadCtx)
		return err
	})
	g.Go(func() error {
		var err error
		settings, err = runtimecfg.Read(loadCtx, dbc)
		return err
	})
	g.Go(func() error {
		mb, hasGPU = gpuMemoryUsedMB(loadCtx)
		if !hasGPU {
			mb, hasGPU = dbc.Queries(loadCtx).GPUUsedMB(loadCtx)
		}
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return &jobsSnapshot{jobs: jobs, ml: ml, health: health, parkedCounts: parkedCounts, settings: settings, gpuMB: mb, hasGPU: hasGPU}, nil
}

// Read waits for the current or next snapshot and always releases its subscription.
func (h *jobsSnapshotHub) Read(ctx context.Context) (*jobsSnapshot, error) {
	ch, unsubscribe, err := h.Subscribe(ctx)
	if err != nil {
		return nil, err
	}
	defer unsubscribe()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-ch:
		return result.snapshot, result.err
	}
}

// Subscribe joins the shared worker; callers must invoke the returned unsubscribe function.
// The context is checked before registration, while request loops handle later cancellation.
func (h *jobsSnapshotHub) Subscribe(ctx context.Context) (<-chan jobsSnapshotResult, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	ch := make(chan jobsSnapshotResult, 1)
	h.mu.Lock()
	run := h.current
	start := false
	if run == nil {
		workerCtx, cancel := context.WithCancel(context.Background())
		wake, stopEvents := h.events.Subscribe("download_jobs", "ml_jobs", "jobs_ui")
		run = &jobsSnapshotRun{ctx: workerCtx, cancel: cancel, wake: wake, stopEvents: stopEvents, subs: make(map[chan jobsSnapshotResult]struct{})}
		h.current = run
	}
	run.subs[ch] = struct{}{}
	if run.ready {
		ch <- jobsSnapshotResult{snapshot: run.latest}
	}
	if !run.started {
		run.started = true
		start = true
	}
	h.mu.Unlock()
	if start {
		go h.run(run)
	}
	var once sync.Once
	unsubscribe := func() { once.Do(func() { h.remove(run, ch) }) }
	return ch, unsubscribe, nil
}

func (h *jobsSnapshotHub) remove(run *jobsSnapshotRun, ch chan jobsSnapshotResult) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(run.subs, ch)
	if len(run.subs) == 0 && h.current == run {
		h.current = nil
		run.stopEvents()
		run.cancel()
	}
}

func (h *jobsSnapshotHub) run(run *jobsSnapshotRun) {
	load := func() error {
		ctx, cancel := context.WithTimeout(run.ctx, 5*time.Second)
		defer cancel()
		snapshot, err := h.load(ctx)
		if run.ctx.Err() != nil {
			return run.ctx.Err()
		}
		if err != nil {
			h.publish(run, jobsSnapshotResult{err: err})
			return err
		}
		h.publish(run, jobsSnapshotResult{snapshot: snapshot})
		return nil
	}
	if err := load(); err != nil {
		return
	}
	var timer *time.Timer
	var timerC <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case <-run.ctx.Done():
			return
		case <-run.wake:
			if timerC == nil {
				timer = time.NewTimer(jobPageNotifyDebounce)
				timerC = timer.C
			}
		case <-timerC:
			timerC = nil
			if err := load(); err != nil {
				return
			}
		}
	}
}

func (h *jobsSnapshotHub) publish(run *jobsSnapshotRun, result jobsSnapshotResult) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.current != run {
		return
	}
	if result.err == nil {
		run.latest, run.ready = result.snapshot, true
	}
	for ch := range run.subs {
		select {
		case ch <- result:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- result:
			default:
			}
		}
	}
	if result.err != nil {
		h.current = nil
		run.stopEvents()
		run.cancel()
	}
}
