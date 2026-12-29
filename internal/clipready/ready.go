// Package clipready decides when a new file can be clipped and records the
// events a clipping agent polls for.
package clipready

import (
	"encoding/base64"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	KindTranscribe        = "transcribe"
	KindAudioEvents       = "audio_events"
	KindDiarize           = "diarize"
	KindContext           = "context_windows"
	EventVideoCreated     = "video.created"
	EventDownloadFailed   = "video.download_failed"
	EventJobCompleted     = "job.completed"
	EventJobFailed        = "job.failed"
	EventReady            = "video.ready_for_clipping"
	EventStitchCreated    = "stitch.project_created"
	EventStitchUpdated    = "stitch.project_updated"
	EventExportCompleted  = "export.completed"
	EventExportFailed     = "export.failed"
	EventLiveStarted      = "live.started"
	EventLiveEnded        = "live.ended"
	EventYouTubePublished = "youtube.published"
	EventYouTubeFailed    = "youtube.failed"
)

// Gates is what a video still has to finish before clipping.
// Audio and diarize are required only when that model is on and the creator
// still asks for them. A transcript is always required.
type Gates struct {
	WantTranscript bool
	WantAudio      bool
	WantDiarize    bool
}

// Status is the current state of each analysis. "ready" means the artifact is
// in and no claimable job is still working on it.
type Status struct {
	Transcript string
	Audio      string
	Diarize    string
}

// Analysis is one kind in a readiness report.
type Analysis struct {
	Status   string `json:"status"`
	Required bool   `json:"required"`
}

// Analyses is the three clipping inputs.
type Analyses struct {
	Transcribe  Analysis `json:"transcribe"`
	AudioEvents Analysis `json:"audio_events"`
	Diarize     Analysis `json:"diarize"`
}

// KnownAnalyses is the fixed set a creator can turn on.
func KnownAnalyses() []string {
	return []string{KindTranscribe, KindAudioEvents, KindDiarize}
}

// NormalizeAnalyses returns the known kinds in pipeline order.
// Unknown names are an error. An empty list is an error.
func NormalizeAnalyses(in []string) ([]string, error) {
	want := map[string]bool{}
	for _, raw := range in {
		kind := strings.ToLower(strings.TrimSpace(raw))
		if kind == "" {
			continue
		}
		if !slices.Contains(KnownAnalyses(), kind) {
			return nil, fmt.Errorf("unknown analysis %q", kind)
		}
		want[kind] = true
	}
	if len(want) == 0 {
		return nil, fmt.Errorf("analyses must include transcribe, audio_events, or diarize")
	}
	out := make([]string, 0, 3)
	for _, kind := range KnownAnalyses() {
		if want[kind] {
			out = append(out, kind)
		}
	}
	return out, nil
}

// Blocking reports a job status that still owns the analysis.
func Blocking(status string) bool {
	switch status {
	case "queued", "processing", "retry_wait", "waiting_model", "waiting_assets":
		return true
	default:
		return false
	}
}

// AnalysisStatus folds an artifact and the newest job into one status word.
// done is the stored transcript, event set, or speaker turns.
// active is a claimable job status, or empty.
// terminal is a finished job or set status such as failed or succeeded.
func AnalysisStatus(done bool, active, terminal string) string {
	if done && !Blocking(active) {
		return "ready"
	}
	if Blocking(active) {
		return active
	}
	if terminal == "failed" {
		return "failed"
	}
	return "missing"
}

// Ready reports whether every required analysis is ready.
// The second result lists the kinds that are still required and not ready.
func Ready(g Gates, st Status) (bool, []string) {
	var waiting []string
	if g.WantTranscript && st.Transcript != "ready" {
		waiting = append(waiting, KindTranscribe)
	}
	// Audio-event analysis is optional context evidence. Missing or queued
	// audio artifacts never block a video from becoming clip-ready.
	if g.WantDiarize && st.Diarize != "ready" {
		waiting = append(waiting, KindDiarize)
	}
	return len(waiting) == 0, waiting
}

// Report builds the readiness body from gates and statuses.
func Report(videoID string, g Gates, st Status) (bool, Analyses) {
	ok, _ := Ready(g, st)
	return ok, Analyses{
		Transcribe:  Analysis{Status: st.Transcript, Required: g.WantTranscript},
		AudioEvents: Analysis{Status: st.Audio, Required: g.WantAudio},
		Diarize:     Analysis{Status: st.Diarize, Required: g.WantDiarize},
	}
}

// Available lists the kinds whose status is ready, in pipeline order.
func Available(st Status) []string {
	var out []string
	if st.Transcript == "ready" {
		out = append(out, KindTranscribe)
	}
	if st.Audio == "ready" {
		out = append(out, KindAudioEvents)
	}
	if st.Diarize == "ready" {
		out = append(out, KindDiarize)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

const (
	newVideoDefaultLimit int32 = 50
	newVideoMaxLimit     int32 = 500
)

// newVideoRow is one archived file in list order (created_at, id).
type newVideoRow struct {
	ID        string
	CreatedAt time.Time
}

// newVideoQuery is the keyset passed to ListVideosIngestedSince.
// TotalSince is the caller's since filter. Since and AfterID are the page position.
type newVideoQuery struct {
	Since      time.Time
	AfterID    string
	Limit      int32
	TotalSince time.Time
}

func normalizeNewVideoLimit(limit int32) int32 {
	if limit <= 0 {
		return newVideoDefaultLimit
	}
	if limit > newVideoMaxLimit {
		return newVideoMaxLimit
	}
	return limit
}

// resolveNewVideoQuery accepts cursor as the opaque form of the after_id keyset.
// A cursor at or after since moves the page. A cursor before since keeps the since filter.
func resolveNewVideoQuery(since time.Time, afterID, cursor string, limit int32) (newVideoQuery, error) {
	if since.IsZero() {
		return newVideoQuery{}, fmt.Errorf("since is required")
	}
	since = since.UTC()
	afterID = strings.TrimSpace(afterID)
	if afterID != "" {
		parsed, err := uuid.Parse(afterID)
		if err != nil {
			return newVideoQuery{}, fmt.Errorf("invalid after_id")
		}
		afterID = parsed.String()
	}
	q := newVideoQuery{
		Since:      since,
		AfterID:    afterID,
		Limit:      normalizeNewVideoLimit(limit),
		TotalSince: since,
	}
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return q, nil
	}
	cTime, cID, err := decodeNewVideoCursor(cursor)
	if err != nil {
		return newVideoQuery{}, err
	}
	if afterID != "" && afterID != cID {
		return newVideoQuery{}, fmt.Errorf("invalid cursor")
	}
	if cTime.Before(since) {
		q.AfterID = ""
		return q, nil
	}
	q.Since = cTime
	q.AfterID = cID
	return q, nil
}

// encodeNewVideoCursor packs the list keyset (created_at, video id).
func encodeNewVideoCursor(at time.Time, id string) (string, error) {
	parsed, err := uuid.Parse(strings.TrimSpace(id))
	if err != nil {
		return "", fmt.Errorf("invalid video id")
	}
	payload := at.UTC().Format(time.RFC3339Nano) + "|" + parsed.String()
	return base64.StdEncoding.EncodeToString([]byte(payload)), nil
}

func decodeNewVideoCursor(raw string) (time.Time, string, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, "", fmt.Errorf("invalid cursor")
	}
	text, id, ok := strings.Cut(string(decoded), "|")
	if !ok {
		return time.Time{}, "", fmt.Errorf("invalid cursor")
	}
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}, "", fmt.Errorf("invalid cursor")
	}
	parsed, err := uuid.Parse(strings.TrimSpace(id))
	if err != nil {
		return time.Time{}, "", fmt.Errorf("invalid cursor")
	}
	return at.UTC(), parsed.String(), nil
}

// newVideoSelected matches ListVideosIngestedSince. after_id empty is created_at > since.
// A set after_id is the tuple (created_at, id) > (since, after_id), so rows that share since are kept.
func newVideoSelected(row newVideoRow, q newVideoQuery) bool {
	at := row.CreatedAt.UTC()
	since := q.Since.UTC()
	if q.AfterID == "" {
		return at.After(since)
	}
	if at.After(since) {
		return true
	}
	return at.Equal(since) && row.ID > q.AfterID
}

// pageNewVideoIDs pages an in-memory stub the same way the list query pages.
// total counts rows after since and ignores the page cursor.
func pageNewVideoIDs(rows []newVideoRow, since time.Time, afterID, cursor string, limit int32) (ids []string, next string, total int, err error) {
	q, err := resolveNewVideoQuery(since, afterID, cursor, limit)
	if err != nil {
		return nil, "", 0, err
	}
	ordered := make([]newVideoRow, len(rows))
	copy(ordered, rows)
	for i := range ordered {
		ordered[i].CreatedAt = ordered[i].CreatedAt.UTC()
		id := strings.TrimSpace(ordered[i].ID)
		if parsed, perr := uuid.Parse(id); perr == nil {
			id = parsed.String()
		}
		ordered[i].ID = id
	}
	sort.Slice(ordered, func(i, j int) bool {
		if !ordered[i].CreatedAt.Equal(ordered[j].CreatedAt) {
			return ordered[i].CreatedAt.Before(ordered[j].CreatedAt)
		}
		return ordered[i].ID < ordered[j].ID
	})
	totalSince := q.TotalSince.UTC()
	selected := make([]newVideoRow, 0, q.Limit)
	more := false
	for _, row := range ordered {
		if row.CreatedAt.After(totalSince) {
			total++
		}
		if !newVideoSelected(row, q) {
			continue
		}
		if len(selected) >= int(q.Limit) {
			more = true
			continue
		}
		selected = append(selected, row)
	}
	ids = make([]string, 0, len(selected))
	for _, row := range selected {
		ids = append(ids, row.ID)
	}
	if more && len(selected) > 0 {
		last := selected[len(selected)-1]
		next, err = encodeNewVideoCursor(last.CreatedAt, last.ID)
		if err != nil {
			return nil, "", 0, err
		}
	}
	return ids, next, total, nil
}
