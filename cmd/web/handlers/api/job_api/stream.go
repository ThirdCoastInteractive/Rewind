package job_api

import (
	"context"
	"errors"
	"time"
)

// jobStreamHeartbeat keeps an SSE connection open. It must not read the database.
const jobStreamHeartbeat = 20 * time.Second

// jobPageNotifyDebounce coalesces download_jobs and ml_jobs bursts.
// A tab lists jobs at most once per window.
const jobPageNotifyDebounce = 250 * time.Millisecond

// errJobStreamClosed is a client disconnect after the response is committed.
var errJobStreamClosed = errors.New("job stream closed")

// streamOnNotify reads once on connect. Later reads wait for wake.
// A positive debounce coalesces bursts. heartbeat never calls read.
// wake must stay open; Unsubscribe does not close it.
func streamOnNotify(ctx context.Context, wake <-chan struct{}, heartbeat <-chan time.Time, debounce time.Duration, read func() error, beat func() error) error {
	if ctx.Err() != nil {
		return nil
	}
	if err := read(); err != nil {
		return streamNotifyErr(ctx, err)
	}
	var (
		timer  *time.Timer
		timerC <-chan time.Time
	)
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	arm := func() {
		if timerC != nil {
			return
		}
		if timer == nil {
			timer = time.NewTimer(debounce)
		} else {
			timer.Reset(debounce)
		}
		timerC = timer.C
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
			if ctx.Err() != nil {
				return nil
			}
			if debounce <= 0 {
				if err := read(); err != nil {
					return streamNotifyErr(ctx, err)
				}
				continue
			}
			arm()
		case <-timerC:
			timerC = nil
			if ctx.Err() != nil {
				return nil
			}
			if err := read(); err != nil {
				return streamNotifyErr(ctx, err)
			}
		case <-heartbeat:
			if ctx.Err() != nil {
				return nil
			}
			if beat == nil {
				continue
			}
			if err := beat(); err != nil {
				return streamNotifyErr(ctx, err)
			}
		}
	}
}

func streamNotifyErr(ctx context.Context, err error) error {
	if err == nil || ctx.Err() != nil || errors.Is(err, errJobStreamClosed) {
		return nil
	}
	return err
}

// patchIfChanged sends a fragment only when its HTML differs from the last patch.
func patchIfChanged(last map[string]string, key, html string, patch func(string) error) error {
	if html == last[key] {
		return nil
	}
	if err := patch(html); err != nil {
		return err
	}
	last[key] = html
	return nil
}
