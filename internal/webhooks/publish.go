package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// Publish appends one domain event and queues a delivery for each match.
func Publish(ctx context.Context, q *db.Queries, eventType string, videoID pgtype.UUID, data map[string]any) error {
	if q == nil {
		return nil
	}
	if data == nil {
		data = map[string]any{}
	}
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	ev, err := q.InsertDomainEvent(ctx, &db.InsertDomainEventParams{
		Type:    eventType,
		VideoID: videoID,
		Data:    body,
	})
	if err != nil {
		return err
	}
	return Fanout(ctx, q, ev)
}

// PublishReady records video.ready_for_clipping once and queues its deliveries.
// A repeat call is a no-op.
func PublishReady(ctx context.Context, q *db.Queries, videoID pgtype.UUID, data []byte) error {
	if q == nil {
		return nil
	}
	ev, err := q.InsertReadyForClipping(ctx, &db.InsertReadyForClippingParams{
		VideoID: videoID,
		Data:    data,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	return Fanout(ctx, q, ev)
}

// PublishEpisodeReady atomically inserts the unique event and its webhook outbox deliveries.
func PublishEpisodeReady(ctx context.Context, q *db.Queries, videoID pgtype.UUID, data []byte) error {
	if q == nil {
		return nil
	}
	txq, tx, err := q.BeginTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ev, err := txq.InsertEpisodeReady(ctx, &db.InsertEpisodeReadyParams{VideoID: videoID, Data: data})
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}
	if err := Fanout(ctx, txq, ev); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Fanout queues one pending delivery per active subscription that wants this event.
func Fanout(ctx context.Context, q *db.Queries, ev *db.DomainEvent) error {
	if q == nil || ev == nil {
		return nil
	}
	targets, err := q.ListActiveWebhookTargets(ctx)
	if err != nil {
		return err
	}
	var data map[string]any
	if len(ev.Data) > 0 {
		_ = json.Unmarshal(ev.Data, &data)
	}
	allowed, err := eventAccounts(ctx, q, ev, data)
	if err != nil {
		return err
	}
	for _, target := range targets {
		if target == nil || !Wants(target.EventTypes, target.AutoClip, ev.Type) {
			continue
		}
		if !accountAllowed(target.UserID, allowed) {
			continue
		}
		filter, err := ParseFilter(target.Filter)
		if err != nil || !filter.Match(data) {
			continue
		}
		if err = q.InsertWebhookDelivery(ctx, &db.InsertWebhookDeliveryParams{
			WebhookID: target.ID,
			EventID:   ev.ID,
		}); err != nil {
			return err
		}
	}
	return nil
}

// Envelope is the POST body: id, type, created_at, and data.
func Envelope(id, eventType string, created time.Time, data json.RawMessage) ([]byte, error) {
	if len(data) == 0 {
		data = []byte("{}")
	}
	return json.Marshal(struct {
		ID        string          `json:"id"`
		Type      string          `json:"type"`
		CreatedAt string          `json:"created_at"`
		Data      json.RawMessage `json:"data"`
	}{
		ID:        id,
		Type:      eventType,
		CreatedAt: created.UTC().Format(time.RFC3339Nano),
		Data:      data,
	})
}
