package encode

import (
	"context"
	"errors"
	"testing"
	"thirdcoast.systems/rewind/internal/storage"
	"time"
)

func TestRenderSpaceReserveStopsOnlyChild(t *testing.T) {
	parent := context.Background()
	run, stop := watchRenderSpace(parent, time.Millisecond, func() error { return storage.ErrDiskLow })
	defer stop()
	select {
	case <-run.Done():
		if !errors.Is(context.Cause(run), storage.ErrDiskLow) || parent.Err() != nil {
			t.Fatal("expected disk-low on renderer alone")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not cancel renderer")
	}
}
