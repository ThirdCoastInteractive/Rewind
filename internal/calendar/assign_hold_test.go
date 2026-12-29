package calendar

import "testing"
import "time"

func TestAssignHoldKeepsTheCurrentTime(t *testing.T) {
	when := time.Date(2026, 11, 12, 18, 0, 0, 0, time.UTC)
	existing := Item{ID: "item-1", ProjectID: "project-1", PublishAt: stamp(when)}
	existing.publishAt = when
	same, held := assignHold(existing, when.Add(20*time.Second))
	if !held || !same.Unchanged || same.State != "scheduled_in_rewind" || same.AllowedAction != "stop" || same.Retryable == nil || *same.Retryable {
		t.Fatalf("same minute: %+v held=%v", same, held)
	}
	moved, held := assignHold(existing, when.Add(2*time.Hour))
	if !held || moved.Unchanged || moved.AllowedAction != "reschedule_item" || moved.State != "scheduled_in_rewind" || moved.PublishAt != same.PublishAt {
		t.Fatalf("different minute: %+v", moved)
	}
	open := Item{ID: "item-2"}
	if _, held = assignHold(open, when); held {
		t.Fatal("an item without a time should still be assigned")
	}
}
