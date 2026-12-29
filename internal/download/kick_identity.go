package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// kickIVSPattern is the stable IVS recording path shared by a Kick live
// capture and the public VOD of that same broadcast.
var kickIVSPattern = regexp.MustCompile(`ivs/v1/\d+/[^/"\s]+/\d{4}/\d{2}/\d{2}/\d+/\d+/[^/"\s?]+`)

const kickTimestampSlack int64 = 2

// loadKickInfo fetches metadata for a Kick URL. Tests replace it.
// A probe error must not block archival.
var loadKickInfo = func(ctx context.Context, rawURL string) ([]byte, error) {
	info, err := ytdlpInfo(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	return info, nil
}

type kickBroadcast struct {
	Duration  float64
	IVS       string
	ChannelID string
	Timestamp int64
	CaptureID string
	VideoID   string
	Src       string
}

type kickRow struct {
	ID              pgtype.UUID
	Src             string
	Media           string
	Duration        int32
	PlayableThrough *float64
	IngestOpen      bool
	VideoPath       string
	Info            []byte
}

func (r kickRow) finished() bool {
	return r.Media == "file" && strings.TrimSpace(r.VideoPath) != "" && !r.IngestOpen && r.Duration > 0
}

func kickIVSKey(raw string) string {
	return kickIVSPattern.FindString(raw)
}

// IsKickVODURL reports whether the source is a channel-scoped Kick video.
func IsKickVODURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !isKickHost(u.Hostname()) {
		return false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	return len(parts) == 3 && strings.EqualFold(parts[1], "videos") && parts[2] != "" && u.RawQuery == "" && u.Fragment == ""
}

func kickBroadcastFrom(src string, raw []byte) kickBroadcast {
	out := kickBroadcast{Src: strings.TrimSpace(src), IVS: kickIVSKey(string(raw))}
	var info map[string]any
	if json.Unmarshal(raw, &info) != nil || info == nil {
		return out
	}
	if key, _ := info["rewind_ivs_key"].(string); strings.TrimSpace(key) != "" {
		out.IVS = strings.TrimSpace(key)
	}
	out.Duration, _ = info["duration"].(float64)
	out.ChannelID = savedKickChannelID(info)
	out.Timestamp = kickUnixTimestamp(info)
	if id, _ := info["rewind_capture_id"].(string); strings.TrimSpace(id) != "" {
		out.CaptureID = strings.TrimSpace(id)
	}
	if id, _ := info["id"].(string); strings.TrimSpace(id) != "" {
		out.VideoID = strings.TrimSpace(id)
	}
	if vod, _ := info["rewind_vod_id"].(string); strings.TrimSpace(vod) != "" && out.VideoID == "" {
		out.VideoID = strings.TrimSpace(vod)
	}
	return out
}

func kickUnixTimestamp(info map[string]any) int64 {
	for _, key := range []string{"timestamp", "release_timestamp", "start_timestamp"} {
		switch value := info[key].(type) {
		case float64:
			return unixSeconds(int64(value))
		case json.Number:
			n, err := value.Int64()
			if err == nil {
				return unixSeconds(n)
			}
		}
	}
	return 0
}

func unixSeconds(n int64) int64 {
	if n > 1_000_000_000_000 {
		return n / 1000
	}
	if n < 0 {
		return 0
	}
	return n
}

func (b kickBroadcast) usable() bool {
	return b.IVS != "" || (b.ChannelID != "" && b.Timestamp > 0) || b.CaptureID != "" || kickUUID(b.VideoID) != ""
}

// sameKickBroadcast reports one Kick broadcast. Equal IVS keys match.
// The same channel within a couple of seconds matches. A capture id matches
// the other row's id or a UUID in its source URL. A different broadcast does not.
func sameKickBroadcast(a, b kickBroadcast) bool {
	if a.IVS != "" && a.IVS == b.IVS {
		return true
	}
	if a.ChannelID != "" && a.ChannelID == b.ChannelID && a.Timestamp > 0 && b.Timestamp > 0 {
		delta := a.Timestamp - b.Timestamp
		if delta < 0 {
			delta = -delta
		}
		if delta <= kickTimestampSlack {
			return true
		}
	}
	if kickIDsEqual(a.CaptureID, b.CaptureID) || kickIDsEqual(a.CaptureID, b.VideoID) || kickIDsEqual(b.CaptureID, a.VideoID) {
		return true
	}
	if srcHasKickID(b.Src, a.CaptureID) || srcHasKickID(b.Src, a.VideoID) || srcHasKickID(a.Src, b.CaptureID) || srcHasKickID(a.Src, b.VideoID) {
		return true
	}
	return false
}

func kickIDsEqual(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	return a != "" && strings.EqualFold(a, b)
}

func kickUUID(raw string) string {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return id.String()
}

func srcHasKickID(src, id string) bool {
	id = kickUUID(id)
	if id == "" || src == "" {
		return false
	}
	return strings.Contains(strings.ToLower(src), strings.ToLower(id))
}

// A refreshed metadata duration can describe the whole recording even
// though the playable file ends early. A later completed VOD ingest may also
// leave an old live cursor, so use a matching stored probe to resolve a gap.
func kickCoverageShort(row kickRow, incoming kickBroadcast) bool {
	return row.PlayableThrough != nil && abandonPartialCapture(max(incoming.Duration, float64(row.Duration)), *row.PlayableThrough, false, false)
}

func kickProbeCoverage(v *db.Video, path string) (float64, bool) {
	if v == nil || v.IngestOpen || v.DeletedAt.Valid || v.VideoPath == nil || *v.VideoPath != path || v.ProbeData == nil || v.FileSize == nil {
		return 0, false
	}
	f := v.ProbeData.Format
	size, err := strconv.ParseInt(f.Size, 10, 64)
	if err != nil || size <= 0 || size != *v.FileSize || f.Filename != path {
		return 0, false
	}
	seconds, err := strconv.ParseFloat(f.Duration, 64)
	if err != nil {
		return 0, false
	}
	return publishPlayableDuration(seconds)
}

func pickFinishedKickCapture(incoming kickBroadcast, rows []kickRow) (kickRow, bool) {
	var best kickRow
	found := false
	for _, row := range rows {
		// A closed live capture can be just the playable prefix preserved
		// after interruption. Compare it to the public recording before reuse.
		if !row.finished() || kickCoverageShort(row, incoming) || abandonPartialCapture(incoming.Duration, float64(row.Duration), false, false) {
			continue
		}
		if !sameKickBroadcast(incoming, kickBroadcastFrom(row.Src, row.Info)) {
			continue
		}
		if !found || row.Duration > best.Duration {
			best = row
			found = true
		}
	}
	return best, found
}

// preserveKickReuseFields keeps the capture identity when a metadata refresh
// replaces info JSON with a later extractor payload.
func preserveKickReuseFields(next, previous []byte) []byte {
	var fresh, saved map[string]any
	if json.Unmarshal(next, &fresh) != nil || fresh == nil {
		return next
	}
	if json.Unmarshal(previous, &saved) != nil || saved == nil {
		return next
	}
	for _, key := range []string{"rewind_capture_url", "rewind_ivs_key", "rewind_vod_id"} {
		if strings.TrimSpace(jsonString(fresh[key])) != "" {
			continue
		}
		if value := strings.TrimSpace(jsonString(saved[key])); value != "" {
			fresh[key] = value
		}
	}
	savedID := strings.TrimSpace(jsonString(saved["rewind_capture_id"]))
	freshID := strings.TrimSpace(jsonString(fresh["rewind_capture_id"]))
	if savedID != "" {
		if freshID != "" && !strings.EqualFold(freshID, savedID) && strings.TrimSpace(jsonString(fresh["rewind_vod_id"])) == "" {
			fresh["rewind_vod_id"] = freshID
		}
		fresh["rewind_capture_id"] = savedID
	}
	out, err := json.Marshal(fresh)
	if err != nil {
		return next
	}
	return out
}

func jsonString(value any) string {
	text, _ := value.(string)
	return text
}

func kickChannelFromSrc(src string) string {
	u, err := url.Parse(strings.TrimSpace(src))
	if err != nil || !isKickHost(u.Hostname()) {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return ""
	}
	if strings.EqualFold(parts[0], "videos") || strings.EqualFold(parts[0], "livestreams") {
		return ""
	}
	return parts[0]
}

func parkedKickSrc(channel string, id pgtype.UUID) string {
	channel = strings.Trim(channel, "/")
	if channel == "" {
		channel = "capture"
	}
	return "https://kick.com/" + channel + "/videos/" + uuid.UUID(id.Bytes).String()
}

// TryReuseKickVOD attaches a later Kick VOD URL to the finished capture of the
// same broadcast and returns that capture's download job. A probe failure
// returns no match so archival continues. It does not start a download.
func TryReuseKickVOD(ctx context.Context, q *db.Queries, rawURL string) (*db.DownloadJob, bool, error) {
	rawURL = strings.TrimSpace(rawURL)
	if q == nil || !IsKickVODURL(rawURL) {
		return nil, false, nil
	}
	raw, err := loadKickInfo(ctx, rawURL)
	if err != nil || len(raw) == 0 {
		slog.Warn("kick vod identity probe failed", "url", rawURL, "error", err)
		return nil, false, nil
	}
	incoming := kickBroadcastFrom(rawURL, raw)
	if !incoming.usable() {
		return nil, false, nil
	}
	listed, err := q.ListKickIdentityCandidates(ctx, &db.ListKickIdentityCandidatesParams{
		TenantID: db.OSSTenant(), TargetSrc: rawURL,
	})
	if err != nil {
		return nil, false, err
	}
	rows := make([]kickRow, 0, len(listed))
	for _, row := range listed {
		if row == nil {
			continue
		}
		item := kickRow{
			ID:              row.ID,
			Src:             row.Src,
			Media:           row.Media,
			IngestOpen:      row.IngestOpen,
			PlayableThrough: row.PlayableThrough,
			Info:            row.Info.RawJSON(),
		}
		if row.DurationSeconds != nil {
			item.Duration = *row.DurationSeconds
		}
		if row.VideoPath != nil {
			item.VideoPath = *row.VideoPath
		}
		if item.finished() && kickCoverageShort(item, incoming) && sameKickBroadcast(incoming, kickBroadcastFrom(item.Src, item.Info)) {
			current, err := q.GetVideoByIDAndTenant(ctx, &db.GetVideoByIDAndTenantParams{ID: item.ID, TenantID: db.OSSTenant()})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, false, err
			}
			if through, ok := kickProbeCoverage(current, item.VideoPath); ok {
				item.PlayableThrough = &through
			}
		}
		rows = append(rows, item)
	}
	best, ok := pickFinishedKickCapture(incoming, rows)
	if !ok {
		return nil, false, nil
	}
	job, err := q.GetReusableDownloadJobForVideo(ctx, &db.GetReusableDownloadJobForVideoParams{
		VideoID:  best.ID,
		VideoSrc: best.Src,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if job == nil || job.Kind != "video" || job.Refresh {
		return nil, false, nil
	}
	if err := attachKickVODURL(ctx, q, best, rows, rawURL, incoming.IVS); err != nil {
		return nil, false, err
	}
	return job, true, nil
}

func attachKickVODURL(ctx context.Context, q *db.Queries, best kickRow, rows []kickRow, rawURL, ivsKey string) error {
	if best.Src == rawURL {
		return nil
	}
	for _, row := range rows {
		if row.ID == best.ID || row.Src != rawURL {
			continue
		}
		parked := parkedKickSrc(kickChannelFromSrc(rawURL), row.ID)
		if parked == rawURL || parked == best.Src {
			return fmt.Errorf("kick capture %s cannot park %s", uuid.UUID(best.ID.Bytes), uuid.UUID(row.ID.Bytes))
		}
		n, err := q.UpdateKickLiveVideoSrc(ctx, &db.UpdateKickLiveVideoSrcParams{
			NewSrc: parked,
			ID:     row.ID,
			OldSrc: row.Src,
		})
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("kick row %s no longer owns %s", uuid.UUID(row.ID.Bytes), rawURL)
		}
	}
	key := ivsKey
	if key == "" {
		key = kickBroadcastFrom(best.Src, best.Info).IVS
	}
	n, err := q.RetargetKickCapture(ctx, &db.RetargetKickCaptureParams{
		NewSrc: rawURL,
		IvsKey: key,
		ID:     best.ID,
		OldSrc: best.Src,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("kick capture %s no longer has source %s", uuid.UUID(best.ID.Bytes), best.Src)
	}
	return nil
}
