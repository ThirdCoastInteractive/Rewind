package download

import (
	"testing"

	"thirdcoast.systems/rewind/pkg/ytdlp"
)

func TestCurrentLive(t *testing.T) {
	entries := []ytdlp.FlatEntry{
		{URL: "https://example.com/vod", LiveStatus: "not_live"},
		{URL: "https://example.com/live", LiveStatus: "is_live"},
	}
	got, ok := currentLive(entries)
	if !ok || got != "https://example.com/live" {
		t.Fatalf("got %q %v", got, ok)
	}
	if _, ok = currentLive([]ytdlp.FlatEntry{{LiveStatus: "was_live", URL: "https://example.com/was"}}); ok {
		t.Fatal("was_live is not a start")
	}
	got, ok = currentLive([]ytdlp.FlatEntry{{ID: "abc", LiveStatus: "is_upcoming"}})
	if !ok || got != "abc" {
		t.Fatalf("upcoming %q %v", got, ok)
	}
}
