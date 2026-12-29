package download

import (
	"testing"

	"thirdcoast.systems/rewind/pkg/ytdlp"
)

func TestCatalogEntryHasStats(t *testing.T) {
	ts := int64(1_759_000_000)
	zeroViews := int64(0)
	if !catalogEntryHasStats(ytdlp.FlatEntry{Timestamp: &ts, ViewCount: &zeroViews}) {
		t.Fatal("timestamp with zero views is a catalog stat row")
	}
	if catalogEntryHasStats(ytdlp.FlatEntry{ViewCount: &zeroViews}) {
		t.Fatal("view count without a timestamp is not enough")
	}
	zeroTS := int64(0)
	if catalogEntryHasStats(ytdlp.FlatEntry{Timestamp: &zeroTS}) {
		t.Fatal("zero timestamp is missing")
	}
}

func TestCatalogFormat(t *testing.T) {
	shortDur := 30.0
	cases := []struct {
		name string
		e    ytdlp.FlatEntry
		want string
	}{
		{name: "short flag", e: ytdlp.FlatEntry{MediaType: "short", Duration: &shortDur}, want: "short"},
		{name: "shorts url", e: ytdlp.FlatEntry{URL: "https://rumble.com/shorts/v7g9ldy"}, want: "short"},
		{name: "was live", e: ytdlp.FlatEntry{LiveStatus: "was_live", URL: "https://rumble.com/v1-live.html"}, want: "livestream"},
		{name: "plain video", e: ytdlp.FlatEntry{Duration: &shortDur, URL: "https://rumble.com/v1-clip.html"}, want: "video"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := catalogFormat(tc.e); got != tc.want {
				t.Fatalf("catalogFormat() = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestCatalogAvailability(t *testing.T) {
	if got := catalogAvailability(ytdlp.FlatEntry{Availability: "premium_only"}); got != "members_only" {
		t.Fatalf("premium_only -> %s", got)
	}
	if got := catalogAvailability(ytdlp.FlatEntry{}); got != "public" {
		t.Fatalf("empty -> %s", got)
	}
}
