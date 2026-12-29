package main

import (
	"context"
	"testing"
)

func TestImageGenStaleLeaseDoesNotPublish(t *testing.T) {
	if err := imageGenMayPublish(false, nil); err == nil || err != context.Canceled {
		t.Fatalf("stale lease err=%v", err)
	}
	if err := imageGenMayPublish(true, nil); err != nil {
		t.Fatal(err)
	}
}
