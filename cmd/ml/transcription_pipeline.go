package main

import (
	"context"
	"sync"

	"thirdcoast.systems/rewind/internal/transcription"
)

// runCaptionBatch runs at most limit caption slices concurrently. It waits for
// every started slice so successful stores are retained when a peer fails.
func runCaptionBatch(ctx context.Context, plans []transcription.CaptionPlan, limit int, run func(context.Context, transcription.CaptionPlan) error) error {
	if len(plans) == 0 {
		return nil
	}
	if limit < 1 {
		limit = 1
	}
	semaphore := make(chan struct{}, limit)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for _, plan := range plans {
		if ctx.Err() != nil {
			break
		}
		select {
		case semaphore <- struct{}{}:
		case <-ctx.Done():
			break
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(plan transcription.CaptionPlan) {
			defer wg.Done()
			defer func() { <-semaphore }()
			if err := run(ctx, plan); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		}(plan)
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}
