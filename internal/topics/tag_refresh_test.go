package topics

import (
	"testing"
	"time"
)

func TestTopicTagReconcileDue(t *testing.T) {
	now := time.Date(2026, 11, 3, 19, 45, 0, 0, time.UTC)
	if !topicTagReconcileDue(time.Time{}, now) {
		t.Fatal("first reconcile is due")
	}
	if topicTagReconcileDue(now.Add(-topicTagReconcileInterval+time.Second), now) {
		t.Fatal("reconcile inside the interval must wait")
	}
	if !topicTagReconcileDue(now.Add(-topicTagReconcileInterval), now) {
		t.Fatal("reconcile is due at the interval")
	}
}
