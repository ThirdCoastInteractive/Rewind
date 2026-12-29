package mcp

import (
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestTimelineToolsRegistered(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "rewind", Version: "test"}, nil)
	RegisterTimelineTools(srv, nil)
	got := listedToolDescriptions(t, srv)
	want := []string{
		"upsert_person",
		"search_people",
		"upsert_topic",
		"search_topics",
		"create_moment",
		"link_moment",
		"search_moments",
		"get_timeline",
		"stitch_from_timeline",
		"distill_topic_to_wiki",
	}
	if len(got) != len(want) {
		names := make([]string, 0, len(got))
		for name := range got {
			names = append(names, name)
		}
		t.Fatalf("tool count %d, want %d: %v", len(got), len(want), names)
	}
	for _, name := range want {
		if _, ok := got[name]; !ok {
			t.Errorf("missing tool %s", name)
		}
	}
}
