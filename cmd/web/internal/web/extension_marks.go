package web

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/ctxkeys"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/videoid"
	"thirdcoast.systems/rewind/pkg/videoinfo"
)

const (
	extensionMarkWindowSeconds = 30
	extensionMarkTitle         = "Marked"
	extensionMarkColor         = "#6ea8fe"
	extensionMarkReasonLibrary = "video is not in the library yet"
	extensionMarkReasonCapture = "capture has not reached this moment"
)

var (
	errExtensionMarkNegative     = errors.New("start_seconds and end_seconds must be >= 0")
	errExtensionMarkInverted     = errors.New("end_seconds must be greater than start_seconds")
	errExtensionMarkTimeRequired = errors.New("marked_at_unix must be greater than 0")
	errExtensionMarkNoBroadcast  = errors.New("broadcast start is not in the video info")
	errExtensionMarkBeforeStart  = errors.New("mark is before the archived broadcast")
	errExtensionMarkPastDuration = errors.New("end is past the video duration")
)

type extensionMarkRequest struct {
	URL               string  `json:"url"`
	Live              bool    `json:"live"`
	StartSeconds      float64 `json:"start_seconds"`
	EndSeconds        float64 `json:"end_seconds"`
	MarkedAtUnix      float64 `json:"marked_at_unix"`
	BehindLiveSeconds float64 `json:"behind_live_seconds"`
}

type extensionMarkResponse struct {
	Status          string   `json:"status"`
	ClipID          string   `json:"clip_id,omitempty"`
	StartSeconds    *float64 `json:"start_seconds,omitempty"`
	EndSeconds      *float64 `json:"end_seconds,omitempty"`
	PlayableThrough *float64 `json:"playable_through,omitempty"`
	Reason          string   `json:"reason,omitempty"`
}

type extensionMarkSpan struct {
	Start float64
	End   float64
}

type extensionMarkGate int

const (
	extensionMarkAllow extensionMarkGate = iota
	extensionMarkWait
	extensionMarkPast
)

// HandleAPIExtensionMark creates a clip from an extension mark, or reports that the capture has not reached it.
func (s *Webserver) HandleAPIExtensionMark(c echo.Context) error {
	if live, _ := c.Request().Context().Value(ctxkeys.LiveProduct).(bool); live {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "not found"})
	}

	user, _, err := s.requireExtensionBearerToken(c)
	if err != nil {
		return err
	}

	var req extensionMarkRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "url is required"})
	}
	if err := validateExtensionMarkRequest(req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}

	ctx := c.Request().Context()
	q := s.dbc.Queries(ctx)
	video, err := lookupExtensionMarkVideo(ctx, q, req.URL)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.JSON(http.StatusOK, extensionMarkResponse{Status: "waiting", Reason: extensionMarkReasonLibrary})
		}
		slog.Error("failed to look up video for extension mark", "error", err, "url", req.URL)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to look up video"})
	}

	var broadcast *float64
	if start, ok := broadcastStartUnix(video.Info); ok {
		broadcast = &start
	}
	span, err := extensionMarkRange(req, broadcast)
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	span.Start = math.Round(span.Start*1000) / 1000
	span.End = math.Round(span.End*1000) / 1000
	if span.End <= span.Start {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": errExtensionMarkInverted.Error()})
	}

	switch extensionMarkAllowed(video.IngestOpen, video.PlayableThrough, video.DurationSeconds, span.End) {
	case extensionMarkWait:
		return c.JSON(http.StatusOK, extensionMarkResponse{
			Status:          "waiting",
			PlayableThrough: video.PlayableThrough,
			Reason:          extensionMarkReasonCapture,
		})
	case extensionMarkPast:
		return c.JSON(http.StatusBadRequest, map[string]string{"error": errExtensionMarkPastDuration.Error()})
	}

	created, err := s.createOrGetExtensionMarkClip(ctx, user.ID, video.ID, span)
	if err != nil {
		slog.Error("failed to create clip from extension mark", "error", err, "url", req.URL, "video_id", video.ID.String())
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create clip"})
	}

	start, end := span.Start, span.End
	return c.JSON(http.StatusOK, extensionMarkResponse{
		Status:       "clip",
		ClipID:       created.ID.String(),
		StartSeconds: &start,
		EndSeconds:   &end,
	})
}

const extensionMarkMaxSeconds = 10 * 365 * 24 * 60 * 60

func validateExtensionMarkRequest(req extensionMarkRequest) error {
	for _, value := range []float64{req.StartSeconds, req.EndSeconds, req.BehindLiveSeconds} {
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > extensionMarkMaxSeconds {
			return errors.New("mark values must be finite and within supported bounds")
		}
	}
	if math.IsNaN(req.MarkedAtUnix) || math.IsInf(req.MarkedAtUnix, 0) || req.MarkedAtUnix > 253402300799 {
		return errors.New("marked_at_unix must be a supported Unix timestamp")
	}
	if req.BehindLiveSeconds < 0 {
		return errors.New("behind_live_seconds must be >= 0")
	}
	if req.MarkedAtUnix < 0 {
		return errors.New("marked_at_unix must be >= 0")
	}
	if req.MarkedAtUnix > 0 && req.MarkedAtUnix > float64(time.Now().Add(5*time.Minute).Unix()) {
		return errors.New("marked_at_unix is too far in the future")
	}
	return nil
}

// createOrGetExtensionMarkClip serializes retries through a unique millisecond range key.
func (s *Webserver) createOrGetExtensionMarkClip(ctx context.Context, userID, videoID pgtype.UUID, span extensionMarkSpan) (*db.Clip, error) {
	// Placeholder clip_id is avoided by locking the unique mark row before creating its clip.
	span.Start = math.Round(span.Start*1000) / 1000
	span.End = math.Round(span.End*1000) / 1000
	if span.Start < 0 || span.End <= span.Start {
		return nil, errExtensionMarkInverted
	}
	tx, err := s.dbc.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	startMS := int64(math.Round(span.Start * 1000))
	endMS := int64(math.Round(span.End * 1000))
	q := db.New(tx)
	key := &db.InsertExtensionMarkParams{UserID: userID, VideoID: videoID, StartMs: startMS, EndMs: endMS}
	if err := q.InsertExtensionMark(ctx, key); err != nil {
		return nil, err
	}
	clipID, err := q.GetExtensionMarkForUpdate(ctx, &db.GetExtensionMarkForUpdateParams{UserID: userID, VideoID: videoID, StartMs: startMS, EndMs: endMS})
	if err != nil {
		return nil, err
	}
	if !clipID.Valid {
		created, err := q.CreateClip(ctx, &db.CreateClipParams{VideoID: videoID, StartTs: span.Start, EndTs: span.End, Duration: span.End - span.Start, Title: extensionMarkTitle, Description: "", Color: extensionMarkColor, Tags: []byte("[]"), CreatedBy: userID})
		if err != nil {
			return nil, err
		}
		clipID = created.ID
		if err := q.SetExtensionMarkClip(ctx, &db.SetExtensionMarkClipParams{ClipID: clipID, UserID: userID, VideoID: videoID, StartMs: startMS, EndMs: endMS}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &db.Clip{ID: clipID}, nil
}

// lookupExtensionMarkVideo uses the archive path's source normalization, then the raw URL.
func lookupExtensionMarkVideo(ctx context.Context, q *db.Queries, rawURL string) (*db.Video, error) {
	rawURL = strings.TrimSpace(rawURL)
	candidates := make([]string, 0, 2)
	seen := map[string]struct{}{}
	add := func(src string) {
		src = strings.TrimSpace(src)
		if src == "" {
			return
		}
		if _, ok := seen[src]; ok {
			return
		}
		seen[src] = struct{}{}
		candidates = append(candidates, src)
	}
	if normalized, _, err := videoid.NormalizeSourceURL(rawURL); err == nil {
		add(normalized)
	}
	add(rawURL)

	for _, src := range candidates {
		video, err := q.SelectVideoBySrc(ctx, &db.SelectVideoBySrcParams{Src: src, TenantID: db.OSSTenant()})
		if err == nil && video != nil {
			return video, nil
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	return nil, pgx.ErrNoRows
}

// extensionMarkRange resolves archive offsets.
// A VOD range is start_seconds/end_seconds on the player clock.
// A live page sends start_seconds 0, end_seconds as the window length, and
// marked_at_unix as the wall-clock end. That end becomes
// marked_at_unix - broadcast start - behind_live_seconds.
// A live range with start_seconds > 0 and end_seconds past it is already
// an archive offset and is not recomputed.
func extensionMarkRange(req extensionMarkRequest, broadcastStart *float64) (extensionMarkSpan, error) {
	if req.StartSeconds < 0 || req.EndSeconds < 0 {
		return extensionMarkSpan{}, errExtensionMarkNegative
	}
	explicitArchive := req.EndSeconds > req.StartSeconds && req.StartSeconds > 0
	pageWindow := req.Live && req.MarkedAtUnix > 0 && req.StartSeconds == 0
	openWall := req.Live && req.MarkedAtUnix > 0 && req.EndSeconds == 0
	if req.Live && req.MarkedAtUnix > 0 && !explicitArchive && !pageWindow && !openWall {
		return extensionMarkSpan{}, errExtensionMarkInverted
	}
	if pageWindow || openWall {
		if broadcastStart == nil {
			return extensionMarkSpan{}, errExtensionMarkNoBroadcast
		}
		offset := req.MarkedAtUnix - *broadcastStart - req.BehindLiveSeconds
		window := req.EndSeconds - req.StartSeconds
		if window <= 0 {
			window = extensionMarkWindowSeconds
		}
		start := offset - window
		if start < 0 {
			start = 0
		}
		if offset <= start {
			return extensionMarkSpan{}, errExtensionMarkBeforeStart
		}
		return extensionMarkSpan{Start: start, End: offset}, nil
	}
	if req.EndSeconds <= req.StartSeconds {
		if req.Live && req.MarkedAtUnix <= 0 {
			return extensionMarkSpan{}, errExtensionMarkTimeRequired
		}
		return extensionMarkSpan{}, errExtensionMarkInverted
	}
	return extensionMarkSpan{Start: req.StartSeconds, End: req.EndSeconds}, nil
}

// broadcastStartUnix reads the first stored yt-dlp unix start: release_timestamp, timestamp, then start_timestamp.
func broadcastStartUnix(info videoinfo.VideoInfo) (float64, bool) {
	raw := info.RawJSON()
	if len(raw) == 0 {
		return 0, false
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 0, false
	}
	for _, key := range []string{"release_timestamp", "timestamp", "start_timestamp"} {
		rawVal, ok := doc[key]
		if !ok {
			continue
		}
		var n float64
		if err := json.Unmarshal(rawVal, &n); err != nil || n <= 0 {
			continue
		}
		return n, true
	}
	return 0, false
}

// extensionMarkAllowed reports whether end is inside the captured prefix.
// Open ingest may only clip through playable_through. Closed ingest may only
// clip through duration_seconds when that duration is set.
func extensionMarkAllowed(ingestOpen bool, playableThrough *float64, durationSeconds *int32, end float64) extensionMarkGate {
	if ingestOpen {
		if playableThrough == nil || end > *playableThrough {
			return extensionMarkWait
		}
		return extensionMarkAllow
	}
	if durationSeconds != nil && end > float64(*durationSeconds) {
		return extensionMarkPast
	}
	if durationSeconds == nil {
		return extensionMarkWait
	}
	return extensionMarkAllow
}
