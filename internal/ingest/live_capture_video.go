package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/videoid"
	"thirdcoast.systems/rewind/pkg/utils/format"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

// EnsureLiveCaptureVideo returns the video row a growing capture can publish
// and transcribe. It reuses download_jobs.video_id when ingest already linked
// one. Otherwise, once yt-dlp has written info.json, it inserts the same src
// ingest will use and leaves video_path empty. A .part capture is never stored
// as video_path. duration_seconds stays unset until CloseVideoIngest; a VOD
// length already in info JSON is not copied onto the row while the download
// is open. OpenVideoIngest marks the row so playable_through updates apply.
// A missing info.json returns a zero id and a nil error so the watcher retries.
func EnsureLiveCaptureVideo(ctx context.Context, q *db.Queries, downloadJobID pgtype.UUID, pageURL string, archivedBy pgtype.UUID, destDir string) (pgtype.UUID, error) {
	if q == nil || !downloadJobID.Valid {
		return pgtype.UUID{}, nil
	}
	linked, ok, err := linkedDownloadVideo(ctx, q, downloadJobID)
	if err != nil {
		return pgtype.UUID{}, err
	}
	if ok {
		if err := q.OpenVideoIngest(ctx, linked); err != nil {
			return pgtype.UUID{}, err
		}
		return linked, nil
	}
	raw, err := readCaptureInfoJSON(destDir)
	if err != nil {
		return pgtype.UUID{}, nil
	}
	var info ytdlpInfo
	if json.Unmarshal(raw, &info) != nil {
		return pgtype.UUID{}, nil
	}
	src, candidates := liveCaptureSrc(ctx, pageURL, info)
	if src == "" {
		return pgtype.UUID{}, nil
	}
	if infoIsLiveSession(info.LiveStatus, info.IsLive, info.WasLive) && isLiveChannelPageURL(src) {
		return pgtype.UUID{}, nil
	}

	var existing *db.Video
	for _, cand := range candidates {
		row, selErr := q.SelectVideoBySrc(ctx, &db.SelectVideoBySrcParams{Src: cand, TenantID: db.OSSTenant()})
		if selErr == nil && row != nil {
			existing = row
			break
		}
		if selErr != nil && !errors.Is(selErr, pgx.ErrNoRows) {
			return pgtype.UUID{}, selErr
		}
	}

	norm := normalizeInfo(raw)
	videoID := pgUUIDFromGoogle(uuid.New())
	title := format.PlainTitle(info.Title)
	comments := []byte("[]")
	owner := archivedBy
	var videoPath, thumbPath *string
	if existing != nil {
		videoID = existing.ID
		src = existing.Src
		owner = existing.ArchivedBy
		comments = existing.Comments
		if len(comments) == 0 {
			comments = []byte("[]")
		}
		videoPath = pathUnlessPart(existing.VideoPath)
		thumbPath = existing.ThumbnailPath
		if title == "" {
			title = existing.Title
		}
	} else if id := strings.TrimSpace(info.ID); id != "" {
		if _, canon, nerr := videoid.NormalizeSourceURL(src); nerr == nil && canon != "" {
			videoID = pgUUIDFromGoogle(videoid.VideoUUID(canon, id))
		}
	}
	if title == "" {
		title = src
	}
	if norm.Tags == nil {
		norm.Tags = []string{}
	}
	infoVI, err := videoinfo.NewVideoInfo(raw)
	if err != nil {
		return pgtype.UUID{}, err
	}
	gradStart, gradEnd, gradAngle := placeholderGradientForVideoID(videoID.String())
	media := "metadata"
	if videoPath != nil && strings.TrimSpace(*videoPath) != "" {
		media = "file"
	}
	video, err := q.InsertVideo(ctx, &db.InsertVideoParams{
		ID:                 videoID,
		Src:                src,
		ArchivedBy:         owner,
		Title:              title,
		ThumbGradientStart: &gradStart,
		ThumbGradientEnd:   &gradEnd,
		ThumbGradientAngle: &gradAngle,
		Description:        norm.Description,
		Tags:               norm.Tags,
		Uploader:           norm.Uploader,
		UploaderID:         norm.UploaderID,
		ChannelID:          norm.ChannelID,
		UploadDate:         norm.UploadDate,
		DurationSeconds:    durationSecondsWhileOpen(norm.DurationSeconds),
		ViewCount:          norm.ViewCount,
		LikeCount:          norm.LikeCount,
		Info:               infoVI,
		Comments:           comments,
		VideoPath:          videoPath,
		ThumbnailPath:      thumbPath,
		Media:              media,
		TenantID:           db.OSSTenant(),
	})
	if err != nil {
		return pgtype.UUID{}, err
	}
	if err := q.LinkDownloadJobVideo(ctx, &db.LinkDownloadJobVideoParams{ID: downloadJobID, VideoID: video.ID}); err != nil {
		return pgtype.UUID{}, err
	}
	if err := q.OpenVideoIngest(ctx, video.ID); err != nil {
		return pgtype.UUID{}, err
	}
	return video.ID, nil
}

// durationSecondsWhileOpen is the duration_seconds value written while a
// download is still running. infoDuration is the length already stored in
// info JSON. It stays there until CloseVideoIngest probes the finished file.
func durationSecondsWhileOpen(infoDuration *int32) *int32 {
	_ = infoDuration
	return nil
}

func linkedDownloadVideo(ctx context.Context, q *db.Queries, id pgtype.UUID) (pgtype.UUID, bool, error) {
	row, err := q.GetDownloadJobByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, false, nil
		}
		return pgtype.UUID{}, false, err
	}
	if row == nil || !row.VideoID.Valid {
		return pgtype.UUID{}, false, nil
	}
	return row.VideoID, true, nil
}

func pathUnlessPart(path *string) *string {
	if path == nil {
		return nil
	}
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(*path)), ".part") {
		return nil
	}
	return path
}

func readCaptureInfoJSON(dir string) ([]byte, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.info.json"))
	if err != nil || len(matches) == 0 {
		return nil, os.ErrNotExist
	}
	var pageInfo []byte
	for _, p := range matches {
		raw, err := os.ReadFile(p)
		if err != nil || !json.Valid(raw) {
			continue
		}
		if strings.EqualFold(filepath.Base(p), "page.info.json") {
			if pageInfo == nil {
				pageInfo = raw
			}
			continue
		}
		return raw, nil
	}
	if pageInfo != nil {
		return pageInfo, nil
	}
	return nil, os.ErrNotExist
}

func liveCaptureSrc(ctx context.Context, pageURL string, info ytdlpInfo) (string, []string) {
	rawJobURL := strings.TrimSpace(pageURL)
	src := rawJobURL
	canonicalDomain := ""
	expandedJobURL := ""
	if src != "" {
		if expanded, err := videoid.ExpandAndCanonicalizeURL(ctx, src); err == nil {
			expandedJobURL = expanded.ExpandedURL
			src = expandedJobURL
			canonicalDomain = expanded.CanonicalDomain
		}
		if normalized, canon, err := videoid.NormalizeSourceURL(src); err == nil && strings.TrimSpace(normalized) != "" {
			src = normalized
			if canon != "" {
				canonicalDomain = canon
			}
		}
	}
	if src == "" {
		src = strings.TrimSpace(info.WebpageURL)
		if src == "" {
			src = strings.TrimSpace(info.OriginalURL)
		}
	}
	resolved, candidates := resolveVideosSrc(videosSrcInput{
		RawJobURL:       rawJobURL,
		ExpandedJobURL:  expandedJobURL,
		JobDerivedSrc:   src,
		WebpageURL:      strings.TrimSpace(info.WebpageURL),
		OriginalURL:     strings.TrimSpace(info.OriginalURL),
		InfoID:          strings.TrimSpace(info.ID),
		CaptureID:       strings.TrimSpace(info.CaptureID),
		CanonicalDomain: canonicalDomain,
		LiveStatus:      info.LiveStatus,
		IsLive:          info.IsLive,
		WasLive:         info.WasLive,
	})
	return resolved, candidates
}
