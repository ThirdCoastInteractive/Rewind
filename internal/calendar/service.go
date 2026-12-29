package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/toolerr"
)

// Service is the channel calendar, its locks, and its series.
type Service struct {
	db *db.DatabaseConnection
}

// New returns a calendar service. A nil database returns nil.
func New(dbc *db.DatabaseConnection) *Service {
	if dbc == nil {
		return nil
	}
	return &Service{db: dbc}
}

func (s *Service) log(ctx context.Context, tx pgx.Tx, actor Actor, action, targetType, targetRef, note string, before, after any) error {
	b, err := json.Marshal(before)
	if err != nil || b == nil {
		b = []byte(`{}`)
	}
	a, err := json.Marshal(after)
	if err != nil || a == nil {
		a = []byte(`{}`)
	}
	if err = txExec(ctx, tx, `
		INSERT INTO calendar_activity (actor, action, target_type, target_ref, before, after, note)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7)`, actor.String(), action, targetType, targetRef, b, a, note); err != nil {
		return err
	}
	// The activity row is the record. Calendar, series, occurrence, and feedback
	// names are not domain events.
	return nil
}

// DefaultChannel uses the original publish channel even if the owner renamed it.
// Both existing and new installations create that channel before any others.
func (s *Service) DefaultChannel(ctx context.Context) (Channel, error) {
	var ch Channel
	err := s.row(ctx, `
		SELECT id::text, name, youtube_channel_id, tz
		FROM publish_channels ORDER BY created_at, id LIMIT 1`).Scan(&ch.ID, &ch.Name, &ch.YouTubeChannelID, &ch.TZ)
	if err == nil {
		return ch, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Channel{}, err
	}
	err = s.row(ctx, `
		INSERT INTO publish_channels (name) VALUES ('My channel')
		ON CONFLICT (lower(name)) DO UPDATE SET name = publish_channels.name
		RETURNING id::text, name, youtube_channel_id, tz`).Scan(&ch.ID, &ch.Name, &ch.YouTubeChannelID, &ch.TZ)
	return ch, err
}

// Channels lists publish destinations.
func (s *Service) Channels(ctx context.Context) ([]Channel, error) {
	rows, err := s.query(ctx, `
		SELECT id::text, name, youtube_channel_id, tz FROM publish_channels ORDER BY lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Channel{}
	for rows.Next() {
		var ch Channel
		if err = rows.Scan(&ch.ID, &ch.Name, &ch.YouTubeChannelID, &ch.TZ); err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

// Quota reports the current Chicago upload window.
func (s *Service) Quota(ctx context.Context, channelID string) (Quota, error) {
	day, reset := quotaReset(time.Now())
	var used int
	var hit *time.Time
	err := s.row(ctx, `
		SELECT uploads_used, limit_hit_at FROM upload_quotas WHERE channel_id=$1 AND day=$2`, channelID, day).Scan(&used, &hit)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	if err != nil {
		return Quota{}, err
	}
	q := Quota{UploadsToday: used, ResetsAt: stamp(reset), CanUpload: true}
	if hit != nil && time.Now().Before(reset) {
		text := stamp(*hit)
		q.LimitHitAt = &text
		q.CanUpload = false
	}
	return q, nil
}

// RecordPublishAttempt counts an upload try and writes the calendar row when YouTube accepts it.
// Preflight refusals do not increment the counter. A daily-limit failure sets limit_hit_at.
func (s *Service) RecordPublishAttempt(ctx context.Context, channelID, projectID, youtubeID, status, publishAt string, limitHit, force bool) error {
	if strings.TrimSpace(channelID) == "" {
		ch, err := s.DefaultChannel(ctx)
		if err != nil {
			return err
		}
		channelID = ch.ID
	}
	q, err := s.Quota(ctx, channelID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(youtubeID) == "" && !limitHit {
		if !q.CanUpload && !force {
			return toolerr.WithCurrent(toolerr.New("QUOTA_EXCEEDED", "daily upload limit is hit"), map[string]any{"resets_at": q.ResetsAt})
		}
		return nil
	}
	day, reset := quotaReset(time.Now())
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = txExec(ctx, tx, `
		INSERT INTO upload_quotas (channel_id, day, uploads_used, resets_at)
		VALUES ($1,$2,1,$3)
		ON CONFLICT (channel_id, day) DO UPDATE
		SET uploads_used = upload_quotas.uploads_used + 1,
		    resets_at = EXCLUDED.resets_at`, channelID, day, reset); err != nil {
		return err
	}
	if limitHit {
		if err = txExec(ctx, tx, `
			UPDATE upload_quotas SET limit_hit_at=now(), resets_at=$3
			WHERE channel_id=$1 AND day=$2`, channelID, day, reset); err != nil {
			return err
		}
		if err = s.log(ctx, tx, Human("henry"), "calendar.quota_hit", "channel", channelID, "daily upload limit", nil, map[string]any{"resets_at": stamp(reset)}); err != nil {
			return err
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		return toolerr.WithCurrent(toolerr.New("QUOTA_EXCEEDED", "daily upload limit is hit"), map[string]any{"resets_at": stamp(reset)})
	}
	when := time.Now()
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(publishAt)); err == nil {
		when = t
	}
	st := status
	if st != "published" && st != "failed" {
		if when.After(time.Now()) {
			st = "scheduled"
		} else {
			st = "published"
		}
	}
	if err = s.upsertPosted(ctx, tx, channelID, projectID, youtubeID, st, when); err != nil {
		return err
	}
	if err = s.log(ctx, tx, Human("henry"), "calendar.item_locked", "project", projectID, youtubeID, nil, map[string]any{"status": st, "publish_at": stamp(when)}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) upsertPosted(ctx context.Context, tx pgx.Tx, channelID, projectID, youtubeID, status string, when time.Time) error {
	meta, err := s.projectMeta(ctx, projectID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	kind := meta.kind
	if kind == "" {
		kind = "long"
	}
	err = txExec(ctx, tx, `
		INSERT INTO calendar_items (channel_id, project_id, kind, show_id, title, thumbnail_url, youtube_video_id, status, publish_at, locked, last_moved_by)
		VALUES ($1,$2,$3,NULLIF($4,'')::uuid,$5,$6,NULLIF($7,''),$8,$9,true,'system')
		ON CONFLICT (project_id) WHERE project_id IS NOT NULL AND status <> 'failed'
		DO UPDATE SET youtube_video_id=EXCLUDED.youtube_video_id,
			status=CASE WHEN EXCLUDED.status='published' OR calendar_items.human_pinned_publish_at IS NULL THEN EXCLUDED.status ELSE calendar_items.status END,
			publish_at=CASE WHEN calendar_items.human_pinned_publish_at IS NULL THEN EXCLUDED.publish_at ELSE calendar_items.publish_at END,
			locked=true, updated_at=now()`,
		channelID, projectID, kind, meta.showID, meta.title, meta.thumb, youtubeID, status, when)
	return err
}
