package webhooks

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/encryption"
)

const (
	claimBatch     = 20
	idleWait       = 5 * time.Second
	busyWait       = 200 * time.Millisecond
	requestTimeout = 10 * time.Second
)

// Run delivers due webhooks until ctx is canceled. It belongs on the web role.
func Run(ctx context.Context, dbc *db.DatabaseConnection, enc *encryption.Manager) {
	if dbc == nil {
		return
	}
	client := &http.Client{Timeout: requestTimeout}
	slog.Info("webhook delivery started")
	for {
		if ctx.Err() != nil {
			return
		}
		n, err := drain(ctx, dbc, client, enc, claimBatch)
		if err != nil && ctx.Err() == nil {
			slog.Warn("webhook delivery", "error", err)
		}
		wait := idleWait
		if n > 0 {
			wait = busyWait
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func drain(ctx context.Context, dbc *db.DatabaseConnection, client *http.Client, enc *encryption.Manager, limit int) (int, error) {
	n := 0
	for n < limit {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		q := dbc.Queries(ctx)
		claim, err := q.ClaimDueWebhookDelivery(ctx)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return n, nil
			}
			return n, err
		}
		if claim == nil {
			return n, nil
		}
		if err = deliverClaim(ctx, q, client, enc, claim); err != nil && ctx.Err() != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func deliverClaim(ctx context.Context, q *db.Queries, client *http.Client, enc *encryption.Manager, claim *db.ClaimDueWebhookDeliveryRow) error {
	hook, err := q.GetWebhook(ctx, claim.WebhookID)
	if err != nil {
		return finishTransport(ctx, q, claim, 0, 0, err)
	}
	headers, err := OpenHeaders(enc, hook.HeadersCiphertext)
	if err != nil {
		return finishTransport(ctx, q, claim, 0, 0, err)
	}
	ev, err := q.GetDomainEvent(ctx, claim.EventID)
	if err != nil {
		return finishTransport(ctx, q, claim, 0, 0, err)
	}
	body, err := EventBody(hook.Delivery, uuidText(ev.ID), ev.Type, ev.CreatedAt.Time, ev.Data)
	if err != nil {
		return finishTransport(ctx, q, claim, 0, 0, err)
	}
	callCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	code, latency, postErr := Post(callCtx, client, Target{
		URL:        hook.URL,
		Secret:     hook.Secret,
		EventType:  ev.Type,
		DeliveryID: uuidText(claim.ID),
		Headers:    headers,
	}, body, time.Now())
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return finishHTTP(ctx, q, claim, hook.Delivery, code, latency, postErr)
}

func finishHTTP(ctx context.Context, q *db.Queries, claim *db.ClaimDueWebhookDeliveryRow, delivery string, code int, latency time.Duration, postErr error) error {
	now := time.Now()
	if postErr == nil && code >= 200 && code < 300 {
		var response *int32
		if code > 0 {
			n := int32(code)
			response = &n
		}
		ms := int32(latency / time.Millisecond)
		if err := q.FinishWebhookDelivery(ctx, &db.FinishWebhookDeliveryParams{
			Status:        "succeeded",
			ResponseCode:  response,
			LatencyMs:     &ms,
			NextAttemptAt: pgtype.Timestamptz{Time: now, Valid: true},
			LastError:     "",
			ID:            claim.ID,
		}); err != nil {
			return err
		}
		return q.NoteWebhookSuccess(ctx, claim.WebhookID)
	}
	if delivery == DeliveryGrokBot && postErr == nil && GrokTerminal(code) {
		return finishTerminal(ctx, q, claim, code, latency, GrokTerminalMessage(code))
	}
	return finishTransport(ctx, q, claim, code, latency, postErr)
}

func finishTerminal(ctx context.Context, q *db.Queries, claim *db.ClaimDueWebhookDeliveryRow, code int, latency time.Duration, message string) error {
	now := time.Now()
	var response *int32
	if code > 0 {
		n := int32(code)
		response = &n
	}
	var ms *int32
	if latency > 0 {
		n := int32(latency / time.Millisecond)
		ms = &n
	}
	return q.FinishWebhookDelivery(ctx, &db.FinishWebhookDeliveryParams{
		Status:        "dead",
		ResponseCode:  response,
		LatencyMs:     ms,
		NextAttemptAt: pgtype.Timestamptz{Time: now, Valid: true},
		LastError:     message,
		ID:            claim.ID,
	})
}

func finishTransport(ctx context.Context, q *db.Queries, claim *db.ClaimDueWebhookDeliveryRow, code int, latency time.Duration, postErr error) error {
	now := time.Now()
	created := claim.CreatedAt.Time
	next, dead := Schedule(created, int(claim.Attempt), now)
	status := "failed"
	if dead {
		status = "dead"
	}
	var response *int32
	if code > 0 {
		n := int32(code)
		response = &n
	}
	var ms *int32
	if latency > 0 {
		n := int32(latency / time.Millisecond)
		ms = &n
	}
	message := "delivery failed"
	if postErr != nil {
		message = clipError(postErr)
	} else if code > 0 {
		message = "non-2xx response"
	}
	if err := q.FinishWebhookDelivery(ctx, &db.FinishWebhookDeliveryParams{
		Status:        status,
		ResponseCode:  response,
		LatencyMs:     ms,
		NextAttemptAt: pgtype.Timestamptz{Time: next, Valid: true},
		LastError:     message,
		ID:            claim.ID,
	}); err != nil {
		return err
	}
	if !dead {
		return nil
	}
	_, err := q.NoteWebhookFailure(ctx, &db.NoteWebhookFailureParams{
		StreakLimit: failureDisableStreak,
		ID:          claim.WebhookID,
	})
	return err
}
