package ytdlp

import (
	"context"
	"errors"
	"testing"
)

func TestFlatDecodesStoredTitle(t *testing.T) {
	got := flatEntryJSON{ID: "a", Title: "Dungeons &amp; Dragons"}.flat()
	if got.Title != "Dungeons & Dragons" {
		t.Fatal(got.Title)
	}
}

func TestListPlaylistEntries_KeepsListingStats(t *testing.T) {
	c := New()
	c.execFn = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		return []byte(`{
			"id": "TheQuartering/videos",
			"entries": [
				{
					"id": "v7fut2y",
					"url": "https://rumble.com/v7fut2y-race.html",
					"title": "Race",
					"timestamp": 1759871246,
					"duration": 792,
					"view_count": 0,
					"like_count": 43,
					"comment_count": 7,
					"live_status": "not_live",
					"channel": "The Quartering",
					"channel_url": "https://rumble.com/c/TheQuartering"
				},
				{"id": "v-no-date", "url": "https://rumble.com/v-no-date.html", "title": "Undated"}
			]
		}`), nil, nil
	}

	entries, err := c.ListPlaylistEntries(context.Background(), "https://rumble.com/c/TheQuartering/videos?page=1")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries: %+v", entries)
	}
	got := entries[0]
	if got.Timestamp == nil || *got.Timestamp != 1759871246 {
		t.Fatalf("timestamp: %+v", got.Timestamp)
	}
	if got.Duration == nil || *got.Duration != 792 {
		t.Fatalf("duration: %+v", got.Duration)
	}
	if got.ViewCount == nil || *got.ViewCount != 0 {
		t.Fatalf("view_count 0 must stay set, got %+v", got.ViewCount)
	}
	if got.LikeCount == nil || *got.LikeCount != 43 || got.CommentCount == nil || *got.CommentCount != 7 {
		t.Fatalf("counts: like=%v comments=%v", got.LikeCount, got.CommentCount)
	}
	if got.LiveStatus != "not_live" || got.ChannelURL != "https://rumble.com/c/TheQuartering" {
		t.Fatalf("identity: %+v", got)
	}
	if entries[1].Timestamp != nil || entries[1].ViewCount != nil {
		t.Fatalf("missing stats must stay nil: %+v", entries[1])
	}
}

func TestListPlaylistEntries_ParsesEntries(t *testing.T) {
	c := New()
	c.execFn = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		return []byte(`{
			"id": "PL123",
			"title": "My Playlist",
			"entries": [
				{"id": "aaa", "url": "https://www.youtube.com/watch?v=aaa", "title": "First"},
				{"id": "bbb", "url": "bbb", "title": "Second"},
				{"id": "", "url": "ccc", "title": "Skipped"}
			]
		}`), nil, nil
	}

	entries, err := c.ListPlaylistEntries(context.Background(), "https://www.youtube.com/playlist?list=PL123")
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries (empty id skipped), got %d: %+v", len(entries), entries)
	}
	if entries[0].ID != "aaa" || entries[0].Title != "First" || entries[0].URL != "https://www.youtube.com/watch?v=aaa" {
		t.Fatalf("unexpected first entry: %+v", entries[0])
	}
	if entries[1].ID != "bbb" || entries[1].URL != "bbb" {
		t.Fatalf("unexpected second entry: %+v", entries[1])
	}
}

func TestListPlaylistEntries_SingleVideo(t *testing.T) {
	c := New()
	c.execFn = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		// Non-playlist URL: yt-dlp emits a single video object with no entries.
		return []byte(`{"id": "abc", "url": "https://www.youtube.com/watch?v=abc", "title": "Solo"}`), nil, nil
	}

	entries, err := c.ListPlaylistEntries(context.Background(), "https://www.youtube.com/watch?v=abc")
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d: %+v", len(entries), entries)
	}
	if entries[0].ID != "abc" || entries[0].Title != "Solo" {
		t.Fatalf("unexpected entry: %+v", entries[0])
	}
}

func TestListPlaylistEntries_SingleVideoNoID(t *testing.T) {
	c := New()
	c.execFn = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		return []byte(`{"title": "No ID here"}`), nil, nil
	}

	entries, err := c.ListPlaylistEntries(context.Background(), "https://example.com/thing")
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries, got %d: %+v", len(entries), entries)
	}
}

func TestListPlaylistEntries_AllEntriesMissingID(t *testing.T) {
	c := New()
	c.execFn = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		return []byte(`{"id":"PL","entries":[{"url":"https://rumble.com/v1.html","ie_key":"Rumble","_type":"url"}]}`), nil, nil
	}

	_, err := c.ListPlaylistEntries(context.Background(), "https://rumble.com/c/example/videos?page=1")
	if err == nil {
		t.Fatal("expected error when every playlist entry lacks an id")
	}
}

func TestListPlaylistEntries_EmptyEntries(t *testing.T) {
	c := New()
	c.execFn = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		return []byte(`{"id":"PL","entries":[]}`), nil, nil
	}

	entries, err := c.ListPlaylistEntries(context.Background(), "https://rumble.com/c/example/videos?page=9")
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries, got %d", len(entries))
	}
}

func TestListPlaylistEntries_EmptyURL(t *testing.T) {
	c := New()
	_, err := c.ListPlaylistEntries(context.Background(), "  ")
	if err == nil {
		t.Fatalf("expected error for empty url")
	}
}

func TestListPlaylistEntries_WrapsExecError(t *testing.T) {
	c := New()
	c.execFn = func(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
		return []byte("out"), []byte("err"), errors.New("boom")
	}

	_, err := c.ListPlaylistEntries(context.Background(), "https://www.youtube.com/playlist?list=PL123")
	if err == nil {
		t.Fatalf("expected error")
	}
	var ee *ExecError
	if !errors.As(err, &ee) {
		t.Fatalf("expected ExecError, got %T", err)
	}
	if ee.Stderr != "err" {
		t.Fatalf("expected stderr=err, got %q", ee.Stderr)
	}
}
