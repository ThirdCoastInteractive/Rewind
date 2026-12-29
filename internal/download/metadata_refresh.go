package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"thirdcoast.systems/rewind/internal/analyzer"
	"thirdcoast.systems/rewind/internal/automarkers"
	"thirdcoast.systems/rewind/internal/channellinks"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/encryption"
	"thirdcoast.systems/rewind/pkg/utils/format"
	"thirdcoast.systems/rewind/pkg/videoinfo"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

const (
	metadataRefreshInterval = 5 * time.Minute
	metadataRefreshBatch    = 3
	metadataRefreshThrottle = 3 * time.Second
)

// metadataRefreshLoop periodically re-fetches title/description/tags/view counts
// and comments for archived videos via yt-dlp --skip-download. It is deliberately
// gentle (small batches, throttled) to respect source rate limits. Followed-
// channel videos are preferred by the claim query's ORDER BY.
func metadataRefreshLoop(ctx context.Context, dbc *db.DatabaseConnection, encMgr *encryption.Manager, ytdlpPath string) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}
	runMetadataRefreshUnit(ctx, dbc, encMgr, ytdlpPath)

	ticker := time.NewTicker(metadataRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runMetadataRefreshUnit(ctx, dbc, encMgr, ytdlpPath)
		}
	}
}

func runMetadataRefreshUnit(ctx context.Context, dbc *db.DatabaseConnection, encMgr *encryption.Manager, ytdlpPath string) {
	q := dbc.Queries(ctx)
	rows, err := q.ClaimVideosForMetadataRefresh(ctx, metadataRefreshBatch)
	if err != nil {
		slog.Warn("metadata refresh claim failed", "error", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	slog.Info("metadata refresh unit", "videos", len(rows))
	// One dirty mark per channel for the batch. The rollup itself runs later
	// from analyzer.Tick, not inside this refresh.
	channels := distinctRefreshChannels(rows)
	defer markChannelsAnalyzerDirty(ctx, q, channels)
	for _, r := range rows {
		if ctx.Err() != nil {
			return
		}
		refreshVideoMetadata(ctx, q, encMgr, ytdlpPath, r)
		select {
		case <-ctx.Done():
			return
		case <-time.After(metadataRefreshThrottle):
		}
	}
	if err := channellinks.ResolvePendingEdges(ctx, q); err != nil {
		slog.Warn("metadata refresh resolve channel edges", "error", err)
	}
}

// refreshVideoMetadata re-fetches one video's info.json (skip-download) and
// updates metadata + comments. Best-effort: failures are logged, not retried
// here (the claim already marked the video refreshed, so it won't be re-picked
// for 7 days).
func refreshVideoMetadata(ctx context.Context, q *db.Queries, encMgr *encryption.Manager, ytdlpPath string, row *db.ClaimVideosForMetadataRefreshRow) {
	src := strings.TrimSpace(row.Src)
	if src == "" || !metadataRefreshableSource(src) {
		return
	}

	client := ytdlp.New()
	client.Path = ytdlpPath
	if cookies, err := q.GetUserCookies(ctx, row.ArchivedBy); err == nil && len(cookies) > 0 {
		if content := generateCookiesFile(encMgr, cookies); strings.TrimSpace(content) != "" {
			client.Cookies = content
		}
	}

	fetchCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var info *ytdlp.Info
	gotInfo := false
	if candidate, captureID, channelID, ok := kickVODCandidate(src, row.Info.RawJSON()); ok {
		vod, vodErr := client.GetInfo(fetchCtx, candidate)
		if vodErr == nil && kickVODMatchesCapture(vod.Raw, captureID, channelID) {
			vod.Raw = preserveKickCaptureIdentity(vod.Raw, captureID)
			updated, err := q.UpdateKickLiveVideoSrc(ctx, &db.UpdateKickLiveVideoSrcParams{
				NewSrc: candidate,
				OldSrc: src,
				ID:     row.ID,
			})
			if err != nil {
				slog.Warn("metadata refresh Kick source update failed", "video_id", uuidString(row.ID), "error", err)
				return
			}
			if updated != 1 {
				return
			}
			info = vod
			gotInfo = true
			slog.Info("metadata refresh reconciled Kick VOD source", "video_id", uuidString(row.ID), "src", candidate)
		} else if vodErr == nil {
			if kickVODIsLive(vod.Raw) {
				// The broadcast still has an active live VOD endpoint. Retry on the
				// existing bounded refresh schedule after it has ended.
				noteVideoAvailability(ctx, q, row.ID, nil, availabilityFromRaw(vod.Raw))
				return
			}
		}
	}
	if !gotInfo {
		var err error
		info, err = client.GetInfo(fetchCtx, src)
		if err != nil {
			slog.Warn("metadata refresh fetch failed", "video_id", uuidString(row.ID), "error", err)
			noteVideoAvailability(ctx, q, row.ID, err, "")
			return
		}
	}
	noteVideoAvailability(ctx, q, row.ID, nil, availabilityFromRaw(info.Raw))
	info.Raw = preserveKickReuseFields(info.Raw, row.Info.RawJSON())

	parsed, ok := parseRefreshMetadata(info.Raw, info.Title)
	if !ok {
		slog.Warn("metadata refresh parse failed", "video_id", uuidString(row.ID))
		return
	}

	title := strings.TrimSpace(parsed.Title)
	if title == "" {
		title = strings.TrimSpace(row.Title)
	}
	uploader := strings.TrimSpace(parsed.Uploader)
	if uploader == "" {
		uploader = row.Uploader
	}
	description := parsed.Description
	if description == "" {
		description = row.Description
	}
	tags := parsed.Tags
	if len(tags) == 0 && len(row.Tags) > 0 {
		tags = row.Tags
	}
	if tags == nil {
		tags = []string{}
	}

	viewCount, likeCount := parsed.ViewCount, parsed.LikeCount
	if viewCount == nil || likeCount == nil {
		if existing, gerr := q.GetVideoByID(ctx, row.ID); gerr == nil && existing != nil {
			if viewCount == nil {
				viewCount = existing.ViewCount
			}
			if likeCount == nil {
				likeCount = existing.LikeCount
			}
		}
	}

	infoVI, err := videoinfo.NewVideoInfo(info.Raw)
	if err != nil {
		slog.Warn("metadata refresh info json failed", "video_id", uuidString(row.ID), "error", err)
	}

	if err := q.RefreshVideoMetadata(ctx, &db.RefreshVideoMetadataParams{
		Title:       title,
		Description: description,
		Tags:        tags,
		ViewCount:   viewCount,
		LikeCount:   likeCount,
		Info:        infoVI,
		Uploader:    uploader,
		ID:          row.ID,
	}); err != nil {
		slog.Warn("metadata refresh update failed", "video_id", uuidString(row.ID), "error", err)
	}

	automarkers.IngestFromInfoJSON(ctx, q, &db.Video{
		ID:              row.ID,
		Description:     description,
		DurationSeconds: row.DurationSeconds,
	}, info.Raw)

	if row.ChannelRowID.Valid {
		if err := channellinks.HarvestVideo(ctx, q, row.ChannelRowID, row.ID, title, description); err != nil {
			slog.Warn("metadata refresh link harvest failed", "video_id", uuidString(row.ID), "error", err)
		}
	}
}

// refreshMetadata is the subset of yt-dlp info.json fields written back on a
// skip-download refresh. Shapes match cmd/ingest/normalize.go.
type refreshMetadata struct {
	Title       string
	Description string
	Tags        []string
	Uploader    string
	ViewCount   *int64
	LikeCount   *int64
}

func parseRefreshMetadata(raw []byte, infoTitle string) (refreshMetadata, bool) {
	out := refreshMetadata{Tags: []string{}, Title: format.PlainTitle(infoTitle)}

	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return out, false
	}

	if v, ok := m["title"].(string); ok {
		if t := format.PlainTitle(v); t != "" {
			out.Title = t
		}
	}
	if v, ok := m["description"].(string); ok {
		out.Description = strings.TrimSpace(v)
	}
	if v, ok := m["uploader"].(string); ok {
		out.Uploader = strings.TrimSpace(v)
	}

	if arr, ok := m["tags"].([]any); ok {
		out.Tags = out.Tags[:0]
		for _, it := range arr {
			s, ok := it.(string)
			if !ok {
				continue
			}
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			out.Tags = append(out.Tags, s)
		}
	}

	if v, ok := m["view_count"].(float64); ok {
		c := int64(v)
		out.ViewCount = &c
	}
	if v, ok := m["like_count"].(float64); ok {
		c := int64(v)
		out.LikeCount = &c
	}

	return out, true
}

func distinctRefreshChannels(rows []*db.ClaimVideosForMetadataRefreshRow) []pgtype.UUID {
	seen := make(map[pgtype.UUID]struct{}, len(rows))
	out := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		if row == nil || !row.ChannelRowID.Valid {
			continue
		}
		if _, ok := seen[row.ChannelRowID]; ok {
			continue
		}
		seen[row.ChannelRowID] = struct{}{}
		out = append(out, row.ChannelRowID)
	}
	return out
}

func markChannelsAnalyzerDirty(ctx context.Context, q *db.Queries, ids []pgtype.UUID) {
	// A cancelled batch still needs the dirty bit; the claim already stamped
	// metadata_refreshed_at, so these videos will not be picked for 7 days.
	ctx = context.WithoutCancel(ctx)
	for _, id := range ids {
		if err := q.TouchChannelAnalyzer(ctx, id); err != nil {
			slog.Warn("channel analyzer dirty", "error", err)
		}
	}
}

// metadataRefreshableSource reports whether yt-dlp can refetch this source.
// Local upload and file URLs are already the archived media.
func metadataRefreshableSource(src string) bool {
	lower := strings.ToLower(strings.TrimSpace(src))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func noteVideoAvailability(ctx context.Context, q *db.Queries, videoID pgtype.UUID, fetchErr error, raw string) {
	state, reached := analyzer.ClassifyAvailability(availabilityProbe(fetchErr), raw)
	if !reached || state == "" {
		return
	}
	if err := q.SetVideoAvailability(ctx, videoID, state); err != nil {
		slog.Warn("metadata refresh availability", "video_id", uuidString(videoID), "error", err)
	}
}

func availabilityFromRaw(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var probe struct {
		Availability string `json:"availability"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return ""
	}
	return probe.Availability
}

// availabilityProbe folds yt-dlp stderr into the error text. ExecError.Error
// is only the exit line, so "Video unavailable" would otherwise be invisible.
func availabilityProbe(err error) error {
	if err == nil {
		return nil
	}
	var ee *ytdlp.ExecError
	if !errors.As(err, &ee) {
		return err
	}
	extra := strings.TrimSpace(ee.Stderr + "\n" + ee.Stdout)
	if extra == "" {
		return err
	}
	return fmt.Errorf("%s: %w", extra, err)
}
