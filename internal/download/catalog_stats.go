package download

import (
	"math"
	"strings"
	"time"

	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/mediaformat"
	"thirdcoast.systems/rewind/pkg/utils/format"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

// catalogEntryHasStats reports whether a flat listing entry already carries
// the public date the decline report needs. View count may be zero.
func catalogEntryHasStats(e ytdlp.FlatEntry) bool {
	return e.Timestamp != nil && *e.Timestamp > 0
}

// catalogFormat maps a listing entry onto video, livestream, or short.
// A short duration alone does not make a Rumble video a short.
func catalogFormat(e ytdlp.FlatEntry) string {
	if strings.EqualFold(strings.TrimSpace(e.MediaType), mediaformat.Short) || strings.Contains(strings.ToLower(e.URL), "/shorts/") {
		return mediaformat.Short
	}
	switch strings.ToLower(strings.TrimSpace(e.LiveStatus)) {
	case "was_live", "is_live", "post_live":
		return mediaformat.Livestream
	}
	return mediaformat.Video
}

// catalogAvailability maps the extractor's premium flag onto the videos check.
func catalogAvailability(e ytdlp.FlatEntry) string {
	switch strings.ToLower(strings.TrimSpace(e.Availability)) {
	case "premium_only", "premium", "subscriber_only", "members_only":
		return "members_only"
	case "public", "unlisted", "private", "deleted", "missing", "unknown":
		return strings.ToLower(strings.TrimSpace(e.Availability))
	default:
		return "public"
	}
}

func catalogStatParams(crawl *db.CatalogCrawl, candidate playlistCandidate) *db.UpsertCatalogStatParams {
	e := candidate.Entry
	title := format.PlainTitle(e.Title)
	if title == "" {
		title = candidate.URL
	}
	uploader := strings.TrimSpace(e.Uploader)
	if uploader == "" {
		uploader = strings.TrimSpace(e.Channel)
	}
	uploadDate := ""
	if e.Timestamp != nil && *e.Timestamp > 0 {
		uploadDate = time.Unix(*e.Timestamp, 0).UTC().Format("2006-01-02")
	}
	return &db.UpsertCatalogStatParams{
		ID:              candidate.UUID,
		Src:             candidate.URL,
		ArchivedBy:      crawl.RequestedBy,
		Title:           title,
		Uploader:        uploader,
		UploadDate:      uploadDate,
		DurationSeconds: durationSeconds(e.Duration),
		ViewCount:       e.ViewCount,
		LikeCount:       e.LikeCount,
		CommentCount:    e.CommentCount,
		ChannelRowID:    crawl.ChannelID,
		Format:          catalogFormat(e),
		Availability:    catalogAvailability(e),
		TenantID:        db.OSSTenant(),
	}
}

func durationSeconds(d *float64) *int32 {
	if d == nil || math.IsNaN(*d) || *d < 0 {
		return nil
	}
	v := int32(math.Round(*d))
	return &v
}
