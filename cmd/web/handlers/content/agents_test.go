package content

import (
	"encoding/json"
	"testing"
	"thirdcoast.systems/rewind/cmd/web/templates"
)

func TestActivityReconnectIsOrderedBoundedAndDeduplicated(t *testing.T) {
	previous := []templates.ActivityEvent{}
	for i := int64(1); i <= 50; i++ {
		previous = append(previous, templates.ActivityEvent{ID: i})
	}
	current := []templates.ActivityEvent{{ID: 50}, {ID: 51}, {ID: 52}}
	got := mergeActivityEvents(previous, current)
	if len(got) != 50 || got[0].ID != 52 || got[49].ID != 3 {
		t.Fatalf("bad resumed history: %#v", got)
	}
	if activityCursor(50, current) != 52 || activityCursor(52, nil) != 52 {
		t.Fatal("cursor regressed")
	}
}
func TestActivityLinksNeverRenderArbitraryURLs(t *testing.T) {
	raw, _ := json.Marshal(map[string]string{"video_id": "https://bad/?token=secret", "project_id": "11111111-1111-4111-8111-111111111111", "token": "secret"})
	got := activityLinks(raw)
	if len(got) != 1 || got["Project"] != "/stitch/11111111-1111-4111-8111-111111111111" {
		t.Fatalf("unexpected links: %#v", got)
	}
}
