package main

import (
	"errors"
	"testing"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/wordalign"
)

func TestAlignmentFailureStopsOnlyRepeatedRejection(t *testing.T) {
	job := &db.MlJob{}
	cause := wordalign.ErrUnconfirmedWord
	first := alignmentFailure(job, 0, cause)
	if status, _, _ := mlJobOutcome(first, 0); status != "retry_wait" {
		t.Fatal(status)
	}
	job.LastError, job.FailureCount = first.Error(), 1
	if status, _, _ := mlJobOutcome(alignmentFailure(job, 0, cause), 1); status != "failed" {
		t.Fatal(status)
	}
	if errors.Is(alignmentFailure(job, 1, cause), errTimingReview) {
		t.Fatal("stopped while still saving words")
	}
	transport := errors.New("model unavailable")
	job.LastError = alignmentFailure(job, 0, transport).Error()
	if errors.Is(alignmentFailure(job, 0, transport), errTimingReview) ||
		errors.Is(alignmentFailure(job, 0, cause), errTimingReview) {
		t.Fatal("infrastructure failure counted as a repeated rejection")
	}
}
