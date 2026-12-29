package calendar

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// ClearPreview counts future assignments and the rules that create more slots.
func (s *Service) ClearPreview(ctx context.Context, channelID string, from time.Time) (*db.CalendarClearPreviewRow, error) {
	var channel pgtype.UUID
	if err := channel.Scan(channelID); err != nil {
		return nil, err
	}
	return s.db.Queries(ctx).CalendarClearPreview(ctx, &db.CalendarClearPreviewParams{
		ChannelID: channel, FromAt: pgtype.Timestamptz{Time: from, Valid: true},
	})
}

// ClearFuture releases unpublished future assignments and optionally stops all
// recurring slots. Existing projects, exports and YouTube uploads are retained.
func (s *Service) ClearFuture(ctx context.Context, actor Actor, channelID string, stopRecurring bool) (*db.CalendarClearFutureRow, error) {
	if err := denyAgent(actor); err != nil {
		return nil, err
	}
	var channel pgtype.UUID
	if err := channel.Scan(channelID); err != nil {
		return nil, err
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	// Wait for any occurrence generator that already holds a series lock, then
	// clear with a fresh snapshot so those newly inserted slots are included.
	if _, err := q.CalendarLockSchedule(ctx, channel); err != nil {
		return nil, err
	}
	result, err := q.CalendarClearFuture(ctx, &db.CalendarClearFutureParams{
		ChannelID: channel, FromAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
		Actor: actor.String(), StopRecurring: stopRecurring,
	})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return result, nil
}
