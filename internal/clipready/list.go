package clipready

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

const (
	maxNewVideos = 50
	maxEvents    = 100
)

// Event is one domain event in the same shape a webhook will POST.
type Event struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	CreatedAt string          `json:"created_at"`
	Data      json.RawMessage `json:"data"`
}

// NewVideo is one archived file plus its clipping readiness.
type NewVideo struct {
	ClipSummary
	TranscriptCoveragePct float64  `json:"transcript_coverage_pct"`
	VideoID               string   `json:"video_id"`
	Title                 string   `json:"title"`
	CreatorID             string   `json:"creator_id,omitempty"`
	ChannelID             string   `json:"channel_id,omitempty"`
	ShowCreatorID         string   `json:"show_creator_id,omitempty"`
	DurationS             *int32   `json:"duration_s,omitempty"`
	PublishedAt           string   `json:"published_at,omitempty"`
	SourceURL             string   `json:"source_url"`
	CreatedAt             string   `json:"created_at"`
	ReadyForClipping      bool     `json:"ready_for_clipping"`
	Analyses              Analyses `json:"analyses"`
}

// ListEvents returns domain events after since. afterID continues a full page.
// types empty returns every type. hasMore is true when another row exists past
// this page. At most maxEvents events are returned.
func ListEvents(ctx context.Context, q *db.Queries, since time.Time, afterID string, types []string, limit int32) ([]Event, bool, error) {
	if q == nil {
		return nil, false, fmt.Errorf("database is required")
	}
	if since.IsZero() {
		return nil, false, fmt.Errorf("since is required")
	}
	if err := requireOptionalUUID(afterID); err != nil {
		return nil, false, fmt.Errorf("invalid after_id")
	}
	limit = clampLimit(limit, maxEvents)
	filter, err := eventTypes(types)
	if err != nil {
		return nil, false, err
	}
	rows, err := q.ListDomainEvents(ctx, &db.ListDomainEventsParams{
		AfterID:  parseOptionalUUID(afterID),
		Since:    pgtype.Timestamptz{Time: since.UTC(), Valid: true},
		Types:    filter,
		RowLimit: limit + 1,
	})
	if err != nil {
		return nil, false, err
	}
	keep, hasMore := rowsPastPage(len(rows), limit)
	rows = rows[:keep]
	out := make([]Event, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		data := row.Data
		if len(data) == 0 {
			data = []byte("{}")
		}
		out = append(out, Event{
			ID:        uuidText(row.ID),
			Type:      row.Type,
			CreatedAt: row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
			Data:      json.RawMessage(data),
		})
	}
	return out, hasMore, nil
}

// rowsPastPage keeps at most limit rows. hasMore is true when the fetch ran past this page.
func rowsPastPage(fetched int, limit int32) (keep int, hasMore bool) {
	if fetched < 0 {
		fetched = 0
	}
	n := int(limit)
	if limit < 0 {
		n = 0
	}
	if fetched > n {
		return n, true
	}
	return fetched, false
}

// ListNewVideos returns files archived after since, with readiness filled in.
func ListNewVideos(ctx context.Context, q *db.Queries, since time.Time, afterID, creatorID, showID string, limit int32) ([]NewVideo, error) {
	if q == nil {
		return nil, fmt.Errorf("database is required")
	}
	if since.IsZero() {
		return nil, fmt.Errorf("since is required")
	}
	if err := requireOptionalUUID(afterID); err != nil {
		return nil, fmt.Errorf("invalid after_id")
	}
	creator, err := parseOptionalFilter(creatorID)
	if err != nil {
		return nil, fmt.Errorf("invalid creator_id")
	}
	show, err := parseOptionalFilter(showID)
	if err != nil {
		return nil, fmt.Errorf("invalid show")
	}
	limit = clampLimit(limit, maxNewVideos)
	rows, err := q.ListVideosIngestedSince(ctx, &db.ListVideosIngestedSinceParams{
		AfterID:       parseOptionalUUID(afterID),
		Since:         pgtype.Timestamptz{Time: since.UTC(), Valid: true},
		CreatorID:     creator,
		ShowCreatorID: show,
		RowLimit:      limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]NewVideo, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		ready, err := Assess(ctx, q, row.ID)
		if err != nil {
			return nil, err
		}
		creatorText := uuidText(row.ShowCreatorID)
		if creatorText == "" {
			creatorText = uuidText(row.ChannelCreatorID)
		}
		out = append(out, NewVideo{
			ClipSummary:           ready.ClipSummary,
			TranscriptCoveragePct: ready.TranscriptCoveragePct,
			VideoID:               uuidText(row.ID),
			Title:                 row.Title,
			CreatorID:             creatorText,
			ChannelID:             uuidText(row.ChannelRowID),
			ShowCreatorID:         uuidText(row.ShowCreatorID),
			DurationS:             row.DurationSeconds,
			PublishedAt:           dateText(row.UploadDate),
			SourceURL:             row.Src,
			CreatedAt:             row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
			ReadyForClipping:      ready.ReadyForClipping,
			Analyses:              ready.Analyses,
		})
	}
	return out, nil
}

func eventTypes(types []string) ([]string, error) {
	if len(types) == 0 {
		return []string{}, nil
	}
	known := map[string]bool{
		EventEpisodeReady:         true,
		EventVideoCreated:         true,
		EventDownloadFailed:       true,
		EventJobCompleted:         true,
		EventJobFailed:            true,
		EventReady:                true,
		EventStitchCreated:        true,
		EventStitchUpdated:        true,
		"stitch.review_submitted": true,
		"stitch.review_sent_back": true,
		"stitch.review_approved":  true,
		"stitch.review_dropped":   true,
		"stitch.review_returned":  true,
		"stitch.review_withdrawn": true,
		"stitch.review_reopened":  true,
		"stitch.review_revised":   true,
		"stitch.review_unlocked":  true,
		EventExportCompleted:      true,
		EventExportFailed:         true,
		EventLiveStarted:          true,
		EventLiveEnded:            true,
		EventYouTubePublished:     true,
		EventYouTubeFailed:        true,
	}
	out := make([]string, 0, len(types))
	for _, raw := range types {
		kind := strings.TrimSpace(raw)
		if kind == "" || kind == "*" {
			return []string{}, nil
		}
		if !known[kind] && !acceptedEventName(kind) {
			return nil, fmt.Errorf("unknown event type %q", kind)
		}
		out = append(out, kind)
	}
	if len(out) == 0 {
		return []string{}, nil
	}
	return out, nil
}

// acceptedEventName allows the calendar, timeline, and wiki event families.
// The suffix after the dot must be non-empty and contain no spaces.
func acceptedEventName(kind string) bool {
	if kind == "wiki.distill" {
		return true
	}
	for _, prefix := range []string{"calendar.", "feedback.", "series.", "occurrence.", "moment.", "topic."} {
		if !strings.HasPrefix(kind, prefix) {
			continue
		}
		rest := kind[len(prefix):]
		return rest != "" && !strings.Contains(rest, " ")
	}
	return false
}

func clampLimit(limit, max int32) int32 {
	if limit <= 0 || limit > max {
		return max
	}
	return limit
}

func requireOptionalUUID(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	_, err := uuid.Parse(raw)
	return err
}

func parseOptionalUUID(raw string) pgtype.UUID {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return pgtype.UUID{}
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: id, Valid: true}
}

func parseOptionalFilter(raw string) (pgtype.UUID, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return pgtype.UUID{}, nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgtype.UUID{Bytes: id, Valid: true}, nil
}
