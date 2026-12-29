package download

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/webhooks"
	"thirdcoast.systems/rewind/pkg/ytdlp"
)

// currentLive returns the first livestream URL in a channel listing.
func currentLive(entries []ytdlp.FlatEntry) (string, bool) {
	for _, entry := range entries {
		switch strings.ToLower(strings.TrimSpace(entry.LiveStatus)) {
		case "is_live", "is_upcoming":
			stream := strings.TrimSpace(entry.URL)
			if stream == "" {
				stream = strings.TrimSpace(entry.ID)
			}
			if stream == "" {
				continue
			}
			return stream, true
		}
	}
	return "", false
}

func observeChannelLive(ctx context.Context, q *db.Queries, watch *db.WatchedChannel, entries []ytdlp.FlatEntry) {
	if q == nil || watch == nil {
		return
	}
	stream, live := currentLive(entries)
	prev := strings.TrimSpace(watch.LiveURL)
	if live && stream == prev {
		return
	}
	now := time.Now().UTC()
	if live {
		if prev != "" {
			publishLive(ctx, q, watch, prev, webhooks.EventLiveEnded, "ended_at", now)
		}
		if err := publishLive(ctx, q, watch, stream, webhooks.EventLiveStarted, "started_at", now); err != nil {
			return
		}
		if err := q.SetWatchedChannelLive(ctx, &db.SetWatchedChannelLiveParams{
			LiveURL:       stream,
			LiveStartedAt: pgtype.Timestamptz{Time: now, Valid: true},
			ID:            watch.ID,
		}); err != nil {
			slog.Warn("watch live state", "watch_id", uuidString(watch.ID), "error", err)
		}
		return
	}
	if prev == "" {
		return
	}
	if err := publishLive(ctx, q, watch, prev, webhooks.EventLiveEnded, "ended_at", now); err != nil {
		return
	}
	if err := q.SetWatchedChannelLive(ctx, &db.SetWatchedChannelLiveParams{LiveURL: "", ID: watch.ID}); err != nil {
		slog.Warn("watch live state", "watch_id", uuidString(watch.ID), "error", err)
	}
}

func publishLive(ctx context.Context, q *db.Queries, watch *db.WatchedChannel, stream, eventType, whenKey string, when time.Time) error {
	data := map[string]any{
		"watch_id":   uuidString(watch.ID),
		"stream_url": stream,
		whenKey:      when.Format(time.RFC3339),
	}
	if watch.ChannelID.Valid {
		data["channel_id"] = uuidString(watch.ChannelID)
	}
	if err := webhooks.Publish(ctx, q, eventType, pgtype.UUID{}, data); err != nil {
		slog.Warn("live event", "watch_id", uuidString(watch.ID), "error", err)
		return err
	}
	return nil
}
