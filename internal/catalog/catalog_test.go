package catalog

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

func TestFeeds(t *testing.T) {
	t.Parallel()

	youtube := Feeds(&db.Channel{
		Platform:     "youtube",
		CanonicalURL: "https://www.youtube.com/@example",
	})
	if len(youtube) != 3 {
		t.Fatalf("youtube feeds = %d, want 3", len(youtube))
	}
	want := []Feed{
		{"videos", "https://www.youtube.com/@example/videos"},
		{"shorts", "https://www.youtube.com/@example/shorts"},
		{"streams", "https://www.youtube.com/@example/streams"},
	}
	for i, f := range want {
		if youtube[i] != f {
			t.Errorf("youtube[%d] = %+v, want %+v", i, youtube[i], f)
		}
	}

	stripped := Feeds(&db.Channel{
		Platform:     "youtube",
		CanonicalURL: "https://www.youtube.com/@example/videos/",
	})
	if len(stripped) != 3 || stripped[0].URL != want[0].URL || stripped[1].URL != want[1].URL || stripped[2].URL != want[2].URL {
		t.Fatalf("youtube suffix strip = %+v, want %+v", stripped, want)
	}

	rumble := Feeds(&db.Channel{
		Platform:     "rumble",
		CanonicalURL: "https://rumble.com/c/example/",
	})
	rumbleWant := []Feed{
		{"videos", "https://rumble.com/c/example/videos"},
		{"shorts", "https://rumble.com/c/example/shorts"},
		{"streams", "https://rumble.com/c/example/livestreams"},
		{"exclusive", "https://rumble.com/c/example/exclusive"},
	}
	if len(rumble) != len(rumbleWant) {
		t.Fatalf("rumble feeds = %+v, want %+v", rumble, rumbleWant)
	}
	for i, f := range rumbleWant {
		if rumble[i] != f {
			t.Errorf("rumble[%d] = %+v, want %+v", i, rumble[i], f)
		}
	}
	fromTab := Feeds(&db.Channel{
		Platform:     "rumble",
		CanonicalURL: "https://rumble.com/c/example/livestreams",
	})
	if len(fromTab) != 4 || fromTab[2].URL != rumbleWant[2].URL {
		t.Fatalf("rumble tab strip = %+v", fromTab)
	}

	other := Feeds(&db.Channel{
		Platform:     "vimeo",
		CanonicalURL: "https://vimeo.com/user/123",
	})
	if len(other) != 1 || other[0] != (Feed{"videos", "https://vimeo.com/user/123"}) {
		t.Fatalf("other platform feeds = %+v, want one videos feed", other)
	}

	if Feeds(nil) != nil {
		t.Fatal("nil channel should return nil")
	}
	if Feeds(&db.Channel{Platform: "youtube", CanonicalURL: "  "}) != nil {
		t.Fatal("empty canonical URL should return nil")
	}
	if Feeds(&db.Channel{Platform: "twitter", CanonicalURL: "https://x.com/foo"}) != nil {
		t.Fatal("twitter must not expose catalog feeds")
	}
}

func TestSkipPlatform(t *testing.T) {
	t.Parallel()
	if !SkipPlatform("twitter") || !SkipPlatform("x") {
		t.Fatal("twitter/x should be skipped")
	}
	if SkipPlatform("youtube") {
		t.Fatal("youtube should be crawled")
	}
}

func TestIndexChannelEmptyCanonicalURL(t *testing.T) {
	t.Parallel()

	_, err := IndexChannel(context.Background(), nil, &db.Channel{Platform: "youtube"}, pgtype.UUID{}, false)
	if err == nil {
		t.Fatal("expected error for empty canonical URL")
	}
	if !strings.Contains(err.Error(), "canonical feed URL") {
		t.Fatalf("error %q, want canonical feed URL", err)
	}

	_, err = IndexChannel(context.Background(), nil, nil, pgtype.UUID{}, false)
	if err == nil {
		t.Fatal("expected error for nil channel")
	}

	_, err = IndexChannel(context.Background(), nil, &db.Channel{
		Platform:     "twitter",
		CanonicalURL: "https://x.com/foo",
	}, pgtype.UUID{}, false)
	if err == nil || !strings.Contains(err.Error(), "Twitter/X") {
		t.Fatalf("twitter index error = %v", err)
	}
}

func TestCrawlRequestFor(t *testing.T) {
	t.Parallel()

	yt := CrawlRequestFor("youtube", "https://www.youtube.com/@example/videos", 101, 100, 10)
	if yt.URL != "https://www.youtube.com/@example/videos" || yt.PlaylistStart != 91 || yt.PlaylistEnd != 200 || yt.NextIndex != 201 || yt.ContinuePartial {
		t.Fatalf("youtube request = %+v", yt)
	}

	first := CrawlRequestFor("rumble", "https://rumble.com/c/example/videos", 1, 100, 10)
	if first.URL != "https://rumble.com/c/example/videos?page=1" || first.PlaylistStart != 0 || first.NextIndex != 2 || !first.ContinuePartial {
		t.Fatalf("rumble first page = %+v", first)
	}
	second := CrawlRequestFor("rumble", "https://rumble.com/c/example/videos", 2, 100, 10)
	if second.URL != "https://rumble.com/c/example/videos?page=2" || second.NextIndex != 3 {
		t.Fatalf("rumble second page = %+v", second)
	}
}

func TestPageRange(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name                string
		next, size, overlap int
		start, end          int
	}{
		{"first page ignores overlap", 1, 100, 10, 1, 100},
		{"later page rewinds overlap", 101, 100, 10, 91, 200},
		{"next below 1 treated as first page", 0, 100, 10, 1, 100},
		{"zero page size uses default", 1, 0, 10, 1, 100},
		{"negative overlap ignored", 101, 100, -5, 101, 200},
		{"overlap clamped to start of playlist", 5, 100, 10, 1, 104},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end := PageRange(tc.next, tc.size, tc.overlap)
			if start != tc.start || end != tc.end {
				t.Fatalf("PageRange(%d,%d,%d) = %d,%d want %d,%d",
					tc.next, tc.size, tc.overlap, start, end, tc.start, tc.end)
			}
		})
	}
}
