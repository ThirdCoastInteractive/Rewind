package stitch

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
)

const MaxYouTubeDescription = 5000
const MaxYouTubeTags = 30
const MaxYouTubeTagLen = 100
const MaxYouTubeChapters = 100
const MaxYouTubeChapterTitle = 100
const MaxYouTubePlaylist = 150

// YouTubeChapter is one upload chapter marker. YouTube requires the first to start at 0.
type YouTubeChapter struct {
	Title        string  `json:"title"`
	StartSeconds float64 `json:"start_seconds"`
}

// NormalizeYouTube trims and validates upload description/tags for YouTube Studio.
func NormalizeYouTube(description string, tags []string) (string, []string, error) {
	description = strings.TrimSpace(description)
	if utf8.RuneCountInString(description) > MaxYouTubeDescription {
		return "", nil, fmt.Errorf("youtube description exceeds %d characters", MaxYouTubeDescription)
	}
	out := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		n := utf8.RuneCountInString(tag)
		if n > MaxYouTubeTagLen {
			return "", nil, fmt.Errorf("youtube tag exceeds %d characters", MaxYouTubeTagLen)
		}
		key := strings.ToLower(tag)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, tag)
	}
	if len(out) > MaxYouTubeTags {
		return "", nil, fmt.Errorf("youtube tags exceed %d entries", MaxYouTubeTags)
	}
	return description, out, nil
}

// NormalizeYouTubePlaylist trims a playlist name. Empty is allowed.
func NormalizeYouTubePlaylist(playlist string) (string, error) {
	playlist = strings.TrimSpace(playlist)
	if utf8.RuneCountInString(playlist) > MaxYouTubePlaylist {
		return "", fmt.Errorf("youtube playlist exceeds %d characters", MaxYouTubePlaylist)
	}
	return playlist, nil
}

// NormalizeYouTubeChapters validates chapter markers. YouTube rejects a timeline whose first chapter does not start at 0.
func NormalizeYouTubeChapters(chapters []YouTubeChapter) ([]YouTubeChapter, error) {
	if len(chapters) > MaxYouTubeChapters {
		return nil, fmt.Errorf("youtube chapters exceed %d entries", MaxYouTubeChapters)
	}
	out := make([]YouTubeChapter, 0, len(chapters))
	for _, chapter := range chapters {
		chapter.Title = strings.TrimSpace(chapter.Title)
		n := utf8.RuneCountInString(chapter.Title)
		if n < 1 || n > MaxYouTubeChapterTitle {
			return nil, fmt.Errorf("youtube chapter title must be 1-%d characters", MaxYouTubeChapterTitle)
		}
		if math.IsNaN(chapter.StartSeconds) || math.IsInf(chapter.StartSeconds, 0) || chapter.StartSeconds < 0 {
			return nil, fmt.Errorf("youtube chapter start_seconds must be a finite number >= 0")
		}
		out = append(out, chapter)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartSeconds < out[j].StartSeconds })
	for i := 1; i < len(out); i++ {
		if out[i].StartSeconds == out[i-1].StartSeconds {
			return nil, fmt.Errorf("youtube chapter start_seconds must be unique")
		}
	}
	if len(out) > 0 && out[0].StartSeconds != 0 {
		return nil, fmt.Errorf("youtube chapters must start at 0")
	}
	return out, nil
}

func decodeYouTubeChapters(raw []byte) ([]YouTubeChapter, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return []YouTubeChapter{}, nil
	}
	var chapters []YouTubeChapter
	if err := json.Unmarshal(raw, &chapters); err != nil {
		return nil, fmt.Errorf("youtube chapters: %w", err)
	}
	if chapters == nil {
		chapters = []YouTubeChapter{}
	}
	return chapters, nil
}

// MarshalYouTubeExport returns the upload package written beside a finished render.
func MarshalYouTubeExport(title, description, playlist string, tags []string, chapters []YouTubeChapter) ([]byte, error) {
	description, tags, err := NormalizeYouTube(description, tags)
	if err != nil {
		return nil, err
	}
	playlist, err = NormalizeYouTubePlaylist(playlist)
	if err != nil {
		return nil, err
	}
	chapters, err = NormalizeYouTubeChapters(chapters)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Title       string           `json:"title"`
		Description string           `json:"description"`
		Tags        []string         `json:"tags"`
		Playlist    string           `json:"playlist"`
		Chapters    []YouTubeChapter `json:"chapters"`
	}{strings.TrimSpace(title), description, tags, playlist, chapters})
}

// SetYouTube stores project upload metadata without bumping document revision.
func (s *Store) SetYouTube(ctx context.Context, owner, project pgtype.UUID, description string, tags []string) (Snapshot, error) {
	description, tags, err := NormalizeYouTube(description, tags)
	if err != nil {
		return Snapshot{}, err
	}
	owner, err = s.ResolveOwner(ctx, owner, project)
	if err != nil {
		return Snapshot{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback(ctx)
	ct, err := sqlcQueries(tx).YoutubeSetYouTubeArgs(ctx, project, owner, description, tags)
	if err != nil {
		return Snapshot{}, err
	}
	if ct == 0 {
		return Snapshot{}, ErrNotFound
	}
	if _, err = sqlcQueries(tx).YoutubeSetYouTube2Args(ctx, uuidText(project)); err != nil {
		return Snapshot{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Snapshot{}, err
	}
	return s.Get(ctx, owner, project)
}

// SetYouTubePackaging stores description, tags, chapters, and playlist in one update without bumping document revision.
func (s *Store) SetYouTubePackaging(ctx context.Context, owner, project pgtype.UUID, description string, tags []string, chapters []YouTubeChapter, playlist string) (Snapshot, error) {
	description, tags, err := NormalizeYouTube(description, tags)
	if err != nil {
		return Snapshot{}, err
	}
	chapters, err = NormalizeYouTubeChapters(chapters)
	if err != nil {
		return Snapshot{}, err
	}
	playlist, err = NormalizeYouTubePlaylist(playlist)
	if err != nil {
		return Snapshot{}, err
	}
	raw, err := json.Marshal(chapters)
	if err != nil {
		return Snapshot{}, err
	}
	owner, err = s.ResolveOwner(ctx, owner, project)
	if err != nil {
		return Snapshot{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback(ctx)
	ct, err := sqlcQueries(tx).YoutubeSetYouTubePackagingArgs(ctx, project, owner, description, tags, string(raw), playlist)
	if err != nil {
		return Snapshot{}, err
	}
	if ct == 0 {
		return Snapshot{}, ErrNotFound
	}
	if _, err = sqlcQueries(tx).YoutubeSetYouTubePackaging2Args(ctx, uuidText(project)); err != nil {
		return Snapshot{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Snapshot{}, err
	}
	return s.Get(ctx, owner, project)
}
