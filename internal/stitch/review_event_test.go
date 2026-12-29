package stitch

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/webhooks"
)

func TestReviewEventFor(t *testing.T) {
	cases := []struct {
		action ReviewAction
		event  string
	}{
		{ActionMarkReview, webhooks.EventStitchReviewSubmitted},
		{ActionMarkUpload, webhooks.EventStitchReviewApproved},
		{ActionClearReview, webhooks.EventStitchReviewSentBack},
		{ActionClearApproval, webhooks.EventStitchReviewSentBack},
		{ActionReturnReview, webhooks.EventStitchReviewReturned},
		{ActionDrop, webhooks.EventStitchReviewDropped},
		{ReviewAction("nope"), ""},
	}
	for _, tc := range cases {
		if got := reviewEventFor(tc.action); got != tc.event {
			t.Fatalf("%s: got %s", tc.action, got)
		}
	}
}

func TestReviewDrift(t *testing.T) {
	event, note := reviewDrift(ReviewUpload, ReviewReady)
	if event != webhooks.EventStitchReviewReopened || note == "" {
		t.Fatalf("reopened %s %s", event, note)
	}
	event, note = reviewDrift(ReviewUpload, ReviewWorking)
	if event != webhooks.EventStitchReviewRevised || note == "" {
		t.Fatalf("revised %s %s", event, note)
	}
	if event, note = reviewDrift(ReviewReady, ReviewWorking); event != "" || note != "" {
		t.Fatalf("withdraw is not a drift: %s %s", event, note)
	}
	data := reviewNoticeData(reviewNotice{
		Result: ReviewResult{Title: "Cold open", Status: ReviewWorking, Changed: true},
		Event:  webhooks.EventStitchReviewWithdrawn,
	})
	if data["summary"] != "Withdrawn: Cold open" {
		t.Fatalf("summary %v", data["summary"])
	}
}

func TestReviewNoticeData(t *testing.T) {
	id := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	data := reviewNoticeData(reviewNotice{
		Result:   ReviewResult{ProjectID: id, Title: "Cold open", Status: ReviewWorking, Changed: true},
		Event:    webhooks.EventStitchReviewSentBack,
		Note:     "fix the open",
		Revision: 4,
		Marks:    []ReviewMark{{Kind: ReviewMarker, StartUS: 1000, Label: "joke"}},
	})
	if data["summary"] != "Sent back: Cold open. fix the open" {
		t.Fatalf("summary %v", data["summary"])
	}
	if data["review_status"] != "" || data["review_note"] != "fix the open" || data["revision"] != int64(4) {
		t.Fatalf("payload %v", data)
	}
	marks, ok := data["review_marks"].([]ReviewMark)
	if !ok || len(marks) != 1 || marks[0].Label != "joke" {
		t.Fatalf("marks %v", data["review_marks"])
	}
	if _, ok := data["review_response"]; ok {
		t.Fatal("empty response was included")
	}

	approved := reviewNoticeData(reviewNotice{
		Result: ReviewResult{ProjectID: id, Title: "Cold open", Status: ReviewUpload, Changed: true},
		Event:  webhooks.EventStitchReviewApproved,
	})
	if approved["summary"] != "Approved: Cold open" {
		t.Fatalf("approved %v", approved["summary"])
	}
	if _, ok := approved["review_note"]; ok {
		t.Fatal("approved payload included a note")
	}
}
