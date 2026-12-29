package analyzer

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// maxChapterVideos is the search-page cap. Lookups must not widen to a channel scan.
const maxChapterVideos = 25

// CreatorChannelIDs returns every channel for the same creator as channelID.
// The original channelID is always included, including when creator_id is null.
func CreatorChannelIDs(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, channelID pgtype.UUID) ([]pgtype.UUID, error) {
	if !channelID.Valid {
		return []pgtype.UUID{channelID}, nil
	}
	rows, err := sqlcQueries(q).CreatorChannelIDsArgs(ctx, channelID)
	if err != nil {
		return nil, err
	}
	var ids []pgtype.UUID
	for _, sqlcRow := range rows {
		var id pgtype.UUID
		if err := sqlcAssign(&id, sqlcRow); err != nil {
			return nil, err
		}
		if id.Valid {
			ids = append(ids, id)
		}
	}
	if err != nil {
		return nil, err
	}
	return withChannelID(ids, channelID), nil
}

func withChannelID(ids []pgtype.UUID, channelID pgtype.UUID) []pgtype.UUID {
	for _, id := range ids {
		if id.Valid && id.Bytes == channelID.Bytes {
			return ids
		}
	}
	out := make([]pgtype.UUID, 0, len(ids)+1)
	out = append(out, channelID)
	return append(out, ids...)
}

// Chapter is one context window shown as a chapter.
type Chapter struct {
	Title   string
	Summary string
	Start   float64
}

// ChapterHit groups chapters for one posted video. VideoID is the canonical UUID string.
type ChapterHit struct {
	VideoID    string
	VideoTitle string
	Chapters   []Chapter
}

// WindowsForVideos loads chapters for the given ids only. An empty list does not query.
// More than maxChapterVideos ids are truncated; this is the search page, not a channel scan.
func WindowsForVideos(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, ids []pgtype.UUID) ([]ChapterHit, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > maxChapterVideos {
		ids = ids[:maxChapterVideos]
	}
	rows, err := sqlcQueries(q).WindowsForVideosArgs(ctx, ids)
	if err != nil {
		return nil, err
	}
	var hits []ChapterHit
	for _, sqlcRow := range rows {
		var videoID pgtype.UUID
		var videoTitle, title, summary string
		var start float64
		if err := func() error {
			if sqlcRow == nil {
				return nil
			}
			if err := sqlcAssign(&videoID, sqlcRow.VideoID); err != nil {
				return err
			}
			if err := sqlcAssign(&videoTitle, sqlcRow.Title); err != nil {
				return err
			}
			if err := sqlcAssign(&title, sqlcRow.Title_2); err != nil {
				return err
			}
			if err := sqlcAssign(&summary, sqlcRow.Summary); err != nil {
				return err
			}
			if err := sqlcAssign(&start, sqlcRow.StartTs); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return nil, err
		}
		id := ""
		if videoID.Valid {
			id = uuid.UUID(videoID.Bytes).String()
		}
		if len(hits) == 0 || hits[len(hits)-1].VideoID != id {
			hits = append(hits, ChapterHit{VideoID: id, VideoTitle: videoTitle})
		}
		last := len(hits) - 1
		hits[last].Chapters = append(hits[last].Chapters, Chapter{Title: title, Summary: summary, Start: start})
	}
	if err != nil {
		return nil, err
	}
	return hits, nil
}

// CapIDs is the handler-facing cap of capIDs.
func CapIDs(ids []string) []string { return capIDs(ids) }

// capIDs keeps at most 25 distinct, non-empty posted video ids, in first-seen order.
func capIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, maxChapterVideos)
	seen := make(map[string]struct{}, maxChapterVideos)
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
		if len(out) == maxChapterVideos {
			break
		}
	}
	return out
}
