package runtimecfg

import (
	"context"
	"testing"
)

func TestPriorityCreatorIDs(t *testing.T) {
	ctx := WithSnapshot(context.Background(), Snapshot{
		"ml.priority_shows": "77dd420f-36ba-4a80-84d6-3cda5047ffae, not-a-uuid, 74a8502f-a33f-4d24-8454-c7e2fa958eae",
	})
	got := PriorityCreatorIDs(ctx)
	if len(got) != 2 {
		t.Fatalf("ids=%d, want 2", len(got))
	}
	if Defaults()["ml.priority_shows"] == "" {
		t.Fatal("ml.priority_shows default is empty")
	}
	if err := Validate("ml.priority_shows", Defaults()["ml.priority_shows"]); err != nil {
		t.Fatal(err)
	}
}
