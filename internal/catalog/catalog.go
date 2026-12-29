// Package catalog creates durable channel-history crawls.
package catalog

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// Feed is one separately pageable surface exposed by a channel platform.
type Feed struct{ Kind, URL string }

// DefaultPageSize is the catalog crawl page width when page_size is unset.
const DefaultPageSize = 100

// CrawlRequest is one catalog tick: which URL to enumerate, the optional
// yt-dlp playlist window, and the next_page_index to store after a non-empty page.
type CrawlRequest struct {
	URL             string
	PlaylistStart   int // 0 means do not pass --playlist-start/--playlist-end
	PlaylistEnd     int
	NextIndex       int
	ContinuePartial bool // keep going when a page is shorter than page_size
}

// CrawlRequestFor plans one tick. Rumble tabs are HTML pages of about 25
// items; playlist-start would re-walk every earlier page, so each tick
// requests ?page=N and continues until a page yields nothing.
func CrawlRequestFor(platform, feedURL string, next, pageSize, overlap int) CrawlRequest {
	if next < 1 {
		next = 1
	}
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	if strings.EqualFold(strings.TrimSpace(platform), "rumble") {
		return CrawlRequest{
			URL:             HTMLPageURL(feedURL, next),
			NextIndex:       next + 1,
			ContinuePartial: true,
		}
	}
	start, end := PageRange(next, pageSize, overlap)
	return CrawlRequest{
		URL:             feedURL,
		PlaylistStart:   start,
		PlaylistEnd:     end,
		NextIndex:       next + pageSize,
		ContinuePartial: false,
	}
}

// HTMLPageURL pins one Rumble results page. Page 1 includes ?page=1 so the
// extractor does not walk every later page in a single yt-dlp process.
func HTMLPageURL(feedURL string, page int) string {
	feedURL = strings.TrimSpace(feedURL)
	if page < 1 {
		page = 1
	}
	join := "?"
	if strings.Contains(feedURL, "?") {
		join = "&"
	}
	return feedURL + join + "page=" + strconv.Itoa(page)
}

// PageRange returns the inclusive [start, end] playlist indices for a crawl page.
// next is 1-based next_page_index. The first page has no overlap; later pages
// rewind by overlap so items near the boundary are not missed. pageSize <= 0
// becomes DefaultPageSize; negative overlap is treated as 0; next < 1 as 1.
func PageRange(next, pageSize, overlap int) (start, end int) {
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	if overlap < 0 {
		overlap = 0
	}
	if next < 1 {
		next = 1
	}
	start = next
	if next > 1 {
		start = max(1, next-overlap)
	}
	end = next + pageSize - 1
	return start, end
}

// SkipPlatform is true for surfaces Rewind will not crawl (X/Twitter anti-bot).
func SkipPlatform(platform string) bool {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "twitter", "x":
		return true
	default:
		return false
	}
}

// Feeds returns the catalog surfaces for a channel.
func Feeds(ch *db.Channel) []Feed {
	if ch == nil || strings.TrimSpace(ch.CanonicalURL) == "" {
		return nil
	}
	if SkipPlatform(ch.Platform) {
		return nil
	}
	base := strings.TrimRight(strings.TrimSpace(ch.CanonicalURL), "/")
	if ch.Platform == "youtube" {
		for _, suffix := range []string{"/videos", "/shorts", "/streams"} {
			base = strings.TrimSuffix(base, suffix)
		}
		return []Feed{{"videos", base + "/videos"}, {"shorts", base + "/shorts"}, {"streams", base + "/streams"}}
	}
	if ch.Platform == "rumble" {
		base = rumbleChannelBase(base)
		return []Feed{
			{"videos", base + "/videos"},
			{"shorts", base + "/shorts"},
			{"streams", base + "/livestreams"},
			{"exclusive", base + "/exclusive"},
		}
	}
	return []Feed{{"videos", base}}
}

// rumbleChannelBase drops a tab segment so /c/name/videos and /c/name share feeds.
// A channel whose slug is itself "videos" (only two path segments) is left alone.
func rumbleChannelBase(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return strings.TrimRight(raw, "/")
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) >= 3 {
		switch strings.ToLower(segs[len(segs)-1]) {
		case "videos", "shorts", "livestreams", "exclusive":
			segs = segs[:len(segs)-1]
			u.Path = "/" + strings.Join(segs, "/")
		}
	}
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/")
}

// IndexChannel creates or refreshes all durable feeds for a channel.
func IndexChannel(ctx context.Context, q *db.Queries, ch *db.Channel, userID pgtype.UUID, refresh bool) ([]*db.CatalogCrawl, error) {
	if ch != nil && SkipPlatform(ch.Platform) {
		return nil, fmt.Errorf("Twitter/X is not crawled")
	}
	feeds := Feeds(ch)
	if len(feeds) == 0 {
		return nil, fmt.Errorf("channel has no canonical feed URL")
	}
	out := make([]*db.CatalogCrawl, 0, len(feeds))
	for _, feed := range feeds {
		row, err := q.CreateCatalogCrawl(ctx, &db.CreateCatalogCrawlParams{ChannelID: ch.ID, RequestedBy: userID, FeedURL: feed.URL, FeedKind: feed.Kind, Platform: ch.Platform, Refresh: refresh})
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// IndexCreator creates channel feeds for every channel linked to creatorID.
func IndexCreator(ctx context.Context, q *db.Queries, creatorID, userID pgtype.UUID, refresh bool) ([]*db.CatalogCrawl, error) {
	channels, err := q.ListChannelsByCreator(ctx, creatorID)
	if err != nil {
		return nil, err
	}
	var out []*db.CatalogCrawl
	for _, ch := range channels {
		if SkipPlatform(ch.Platform) {
			continue
		}
		rows, err := IndexChannel(ctx, q, ch, userID, refresh)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}
