package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/encryption"
)

// Input is a webhook an account or an MCP tool is saving.
// SetHeaders replaces the stored header map. Omit it on update to keep the current headers.
type Input struct {
	URL         string
	EventTypes  []string
	Filter      Filter
	Active      bool
	Description string
	AutoClip    bool
	UserID      pgtype.UUID
	Headers     map[string]string
	SetHeaders  bool
	Delivery    string
}

// Subscription is a webhook without its secret or header values.
// Headers is set only on the create call that stored them.
type Subscription struct {
	ID             string            `json:"id"`
	URL            string            `json:"url"`
	EventTypes     []string          `json:"event_types"`
	Filter         Filter            `json:"filter"`
	Active         bool              `json:"active"`
	Description    string            `json:"description"`
	AutoClip       bool              `json:"auto_clip"`
	FailureStreak  int32             `json:"failure_streak"`
	DisabledReason string            `json:"disabled_reason,omitempty"`
	Secret         string            `json:"secret,omitempty"`
	UserID         string            `json:"user_id,omitempty"`
	HeaderNames    []string          `json:"header_names,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	Delivery       string            `json:"delivery,omitempty"`
}

// Delivery is one row of the log.
type Delivery struct {
	ID           string `json:"id"`
	EventID      string `json:"event_id"`
	Status       string `json:"status"`
	Attempt      int32  `json:"attempt"`
	ResponseCode *int32 `json:"response_code,omitempty"`
	LatencyMs    *int32 `json:"latency_ms,omitempty"`
	LastError    string `json:"last_error,omitempty"`
	CreatedAt    string `json:"created_at"`
}

// Create stores a subscription and returns the secret and header values once.
func Create(ctx context.Context, q *db.Queries, in Input, enc *encryption.Manager) (Subscription, error) {
	if q == nil {
		return Subscription{}, fmt.Errorf("database is required")
	}
	if !in.UserID.Valid {
		return Subscription{}, fmt.Errorf("account is required")
	}
	norm, err := normalizeInput(in)
	if err != nil {
		return Subscription{}, err
	}
	cipher, names, headers, err := headerWrite(enc, in)
	if err != nil {
		return Subscription{}, err
	}
	secret, err := NewSecret()
	if err != nil {
		return Subscription{}, err
	}
	if norm.Delivery == DeliveryGrokBot {
		if err = RequireGrokAuth(in.Headers); err != nil {
			return Subscription{}, err
		}
	}
	row, err := q.InsertWebhook(ctx, &db.InsertWebhookParams{
		URL:               norm.URL,
		EventTypes:        norm.EventTypes,
		Filter:            norm.Filter,
		Active:            norm.Active,
		Description:       norm.Description,
		Secret:            secret,
		AutoClip:          norm.AutoClip,
		UserID:            in.UserID,
		HeadersCiphertext: cipher,
		HeaderNames:       names,
		Delivery:          norm.Delivery,
	})
	if err != nil {
		return Subscription{}, err
	}
	out := subscriptionFromInsert(row)
	out.Secret = secret
	out.Headers = headers
	return out, nil
}

// Update replaces the editable fields. The secret and owner stay put.
// Header values are not returned.
func Update(ctx context.Context, q *db.Queries, id pgtype.UUID, in Input, enc *encryption.Manager) (Subscription, error) {
	if q == nil {
		return Subscription{}, fmt.Errorf("database is required")
	}
	existing, err := Lookup(ctx, q, id)
	if err != nil {
		return Subscription{}, err
	}
	if strings.TrimSpace(in.Delivery) == "" {
		in.Delivery = existing.Delivery
	}
	norm, err := normalizeInput(in)
	if err != nil {
		return Subscription{}, err
	}
	if norm.Delivery == DeliveryGrokBot && in.SetHeaders {
		if err = RequireGrokAuth(in.Headers); err != nil {
			return Subscription{}, err
		}
	}
	cipher, names := "", []string(nil)
	setHeaders := in.SetHeaders
	if setHeaders {
		cipher, names, _, err = headerWrite(enc, in)
		if err != nil {
			return Subscription{}, err
		}
	}
	row, err := q.UpdateWebhook(ctx, &db.UpdateWebhookParams{
		URL:               norm.URL,
		EventTypes:        norm.EventTypes,
		Filter:            norm.Filter,
		Active:            norm.Active,
		Description:       norm.Description,
		AutoClip:          norm.AutoClip,
		SetHeaders:        setHeaders,
		HeadersCiphertext: cipher,
		HeaderNames:       names,
		Delivery:          norm.Delivery,
		ID:                id,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Subscription{}, ErrNotFound
		}
		return Subscription{}, err
	}
	return subscriptionFromUpdate(row), nil
}

// Rotate replaces the secret and returns the new one once.
func Rotate(ctx context.Context, q *db.Queries, id pgtype.UUID) (string, error) {
	if q == nil {
		return "", fmt.Errorf("database is required")
	}
	secret, err := NewSecret()
	if err != nil {
		return "", err
	}
	if _, err = q.RotateWebhookSecret(ctx, &db.RotateWebhookSecretParams{Secret: secret, ID: id}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	return secret, nil
}

// Delete removes a subscription.
func Delete(ctx context.Context, q *db.Queries, id pgtype.UUID) error {
	if q == nil {
		return fmt.Errorf("database is required")
	}
	if _, err := Lookup(ctx, q, id); err != nil {
		return err
	}
	return q.DeleteWebhook(ctx, id)
}

// Listed is one account webhook plus its newest delivery, without secrets.
type Listed struct {
	Subscription
	LastResponseCode *int32 `json:"last_response_code,omitempty"`
	LastDeliveryAt   string `json:"last_delivery_at,omitempty"`
}

// ListForUser returns one account's subscriptions. Header values are omitted.
func ListForUser(ctx context.Context, q *db.Queries, user pgtype.UUID) ([]Listed, error) {
	if q == nil {
		return nil, fmt.Errorf("database is required")
	}
	if !user.Valid {
		return nil, fmt.Errorf("account is required")
	}
	rows, err := q.ListWebhooksForUser(ctx, user)
	if err != nil {
		return nil, err
	}
	out := make([]Listed, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		item := Listed{Subscription: Subscription{
			ID:             uuidText(row.ID),
			URL:            row.URL,
			EventTypes:     row.EventTypes,
			Filter:         mustFilter(row.Filter),
			Active:         row.Active,
			Description:    row.Description,
			AutoClip:       row.AutoClip,
			FailureStreak:  row.FailureStreak,
			DisabledReason: row.DisabledReason,
			UserID:         uuidText(row.UserID),
			HeaderNames:    row.HeaderNames,
			Delivery:       row.Delivery,
		}, LastResponseCode: row.LastResponseCode}
		if row.LastDeliveryAt.Valid {
			item.LastDeliveryAt = row.LastDeliveryAt.Time.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}
	return out, nil
}

func mustFilter(raw []byte) Filter {
	filter, _ := ParseFilter(raw)
	return filter
}

// SetActive turns one account's webhook on or off.
func SetActive(ctx context.Context, q *db.Queries, id, user pgtype.UUID, active bool) error {
	if q == nil {
		return fmt.Errorf("database is required")
	}
	row, err := q.SetWebhookActiveForUser(ctx, &db.SetWebhookActiveForUserParams{Active: active, ID: id, UserID: user})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if row == nil {
		return ErrNotFound
	}
	return nil
}

// Owned reports ErrNotFound when the webhook belongs to another account.
func Owned(row *db.Webhook, user pgtype.UUID) error {
	if row == nil || !sameAccount(row.UserID, user) {
		return ErrNotFound
	}
	return nil
}

// List returns every subscription. Secrets and header values are omitted.
func List(ctx context.Context, q *db.Queries) ([]Subscription, error) {
	if q == nil {
		return nil, fmt.Errorf("database is required")
	}
	rows, err := q.ListWebhooks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Subscription, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, subscriptionFromList(row))
	}
	return out, nil
}

// Deliveries returns the newest log rows for one webhook.
func Deliveries(ctx context.Context, q *db.Queries, id pgtype.UUID, limit int32) ([]Delivery, error) {
	if q == nil {
		return nil, fmt.Errorf("database is required")
	}
	if _, err := Lookup(ctx, q, id); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := q.ListWebhookDeliveries(ctx, &db.ListWebhookDeliveriesParams{WebhookID: id, RowLimit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]Delivery, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		created := ""
		if row.CreatedAt.Valid {
			created = row.CreatedAt.Time.UTC().Format(time.RFC3339Nano)
		}
		out = append(out, Delivery{
			ID:           uuidText(row.ID),
			EventID:      uuidText(row.EventID),
			Status:       row.Status,
			Attempt:      row.Attempt,
			ResponseCode: row.ResponseCode,
			LatencyMs:    row.LatencyMs,
			LastError:    row.LastError,
			CreatedAt:    created,
		})
	}
	return out, nil
}

// Redeliver queues one logged delivery again.
func Redeliver(ctx context.Context, q *db.Queries, webhookID, deliveryID pgtype.UUID) error {
	if q == nil {
		return fmt.Errorf("database is required")
	}
	if _, err := Lookup(ctx, q, webhookID); err != nil {
		return err
	}
	row, err := q.RedeliverWebhook(ctx, &db.RedeliverWebhookParams{ID: deliveryID, WebhookID: webhookID})
	if err != nil || row == nil {
		if errors.Is(err, pgx.ErrNoRows) || row == nil {
			return fmt.Errorf("delivery not found")
		}
		return err
	}
	return nil
}

// TestResult is the immediate POST from test_webhook.
type TestResult struct {
	EventID      string `json:"event_id"`
	DeliveryID   string `json:"delivery_id"`
	ResponseCode int    `json:"response_code,omitempty"`
	LatencyMs    int64  `json:"latency_ms"`
	Error        string `json:"error,omitempty"`
}

// SendTest posts a webhook.test event once and records it. A failure does not
// count toward auto-disable.
func SendTest(ctx context.Context, q *db.Queries, client *http.Client, id pgtype.UUID, enc *encryption.Manager) (TestResult, error) {
	hook, err := Lookup(ctx, q, id)
	if err != nil {
		return TestResult{}, err
	}
	headers, err := OpenHeaders(enc, hook.HeadersCiphertext)
	if err != nil {
		return TestResult{}, err
	}
	body, err := json.Marshal(map[string]any{
		"webhook_id": uuidText(hook.ID),
		"message":    "test",
	})
	if err != nil {
		return TestResult{}, err
	}
	ev, err := q.InsertDomainEvent(ctx, &db.InsertDomainEventParams{
		Type: EventTest,
		Data: body,
	})
	if err != nil {
		return TestResult{}, err
	}
	deliveryID, err := q.InsertWebhookDeliveryReturning(ctx, &db.InsertWebhookDeliveryReturningParams{
		WebhookID: hook.ID,
		EventID:   ev.ID,
	})
	if err != nil {
		return TestResult{}, err
	}
	payload, err := EventBody(hook.Delivery, uuidText(ev.ID), ev.Type, ev.CreatedAt.Time, ev.Data)
	if err != nil {
		return TestResult{}, err
	}
	if client == nil {
		client = &http.Client{Timeout: requestTimeout}
	}
	code, latency, postErr := Post(ctx, client, Target{
		URL:        hook.URL,
		Secret:     hook.Secret,
		EventType:  ev.Type,
		DeliveryID: uuidText(deliveryID),
		Headers:    headers,
	}, payload, time.Now())
	status := "succeeded"
	message := ""
	if postErr != nil || code < 200 || code >= 300 {
		status = "failed"
		message = deliveryFailureMessage(hook.Delivery, code, postErr)
	}
	var response *int32
	if code > 0 {
		n := int32(code)
		response = &n
	}
	ms := int32(latency / time.Millisecond)
	next := time.Now().Add(30 * time.Second)
	if err = q.FinishWebhookDelivery(ctx, &db.FinishWebhookDeliveryParams{
		Status:        status,
		ResponseCode:  response,
		LatencyMs:     &ms,
		NextAttemptAt: pgtype.Timestamptz{Time: next, Valid: true},
		LastError:     message,
		ID:            deliveryID,
	}); err != nil {
		return TestResult{}, err
	}
	result := TestResult{
		EventID:      uuidText(ev.ID),
		DeliveryID:   uuidText(deliveryID),
		ResponseCode: code,
		LatencyMs:    latency.Milliseconds(),
		Error:        message,
	}
	if postErr != nil {
		return result, postErr
	}
	if status != "succeeded" {
		return result, fmt.Errorf("%s", message)
	}
	return result, nil
}

type normalized struct {
	URL         string
	EventTypes  []string
	Filter      []byte
	Active      bool
	Description string
	AutoClip    bool
	Delivery    string
}

// Validate checks a subscription the same way Create does, without writing.
func Validate(in Input) error {
	_, err := normalizeInput(in)
	return err
}

func normalizeInput(in Input) (normalized, error) {
	rawURL, err := ValidateURL(in.URL)
	if err != nil {
		return normalized{}, err
	}
	if len(rawURL) > 2000 {
		return normalized{}, fmt.Errorf("webhook url is too long")
	}
	types, err := NormalizeTypes(in.EventTypes)
	if err != nil {
		return normalized{}, err
	}
	filter, err := in.Filter.JSON()
	if err != nil {
		return normalized{}, err
	}
	if _, err = ParseFilter(filter); err != nil {
		return normalized{}, err
	}
	desc := strings.TrimSpace(in.Description)
	if len(desc) > 500 {
		return normalized{}, fmt.Errorf("description is too long")
	}
	delivery, err := NormalizeDelivery(in.Delivery)
	if err != nil {
		return normalized{}, err
	}
	return normalized{
		URL:         rawURL,
		EventTypes:  types,
		Filter:      filter,
		Active:      in.Active,
		Description: desc,
		AutoClip:    in.AutoClip,
		Delivery:    delivery,
	}, nil
}

func headerWrite(enc *encryption.Manager, in Input) (string, []string, map[string]string, error) {
	if !in.SetHeaders && len(in.Headers) == 0 {
		return "", []string{}, nil, nil
	}
	cipher, names, err := SealHeaders(enc, in.Headers)
	if err != nil {
		return "", nil, nil, err
	}
	norm, _, err := NormalizeHeaders(in.Headers)
	if err != nil {
		return "", nil, nil, err
	}
	return cipher, names, norm, nil
}

func subscriptionFromList(row *db.ListWebhooksRow) Subscription {
	filter, _ := ParseFilter(row.Filter)
	return Subscription{
		ID:             uuidText(row.ID),
		URL:            row.URL,
		EventTypes:     row.EventTypes,
		Filter:         filter,
		Active:         row.Active,
		Description:    row.Description,
		AutoClip:       row.AutoClip,
		FailureStreak:  row.FailureStreak,
		DisabledReason: row.DisabledReason,
		UserID:         uuidText(row.UserID),
		HeaderNames:    row.HeaderNames,
		Delivery:       row.Delivery,
	}
}

func subscriptionFromInsert(row *db.InsertWebhookRow) Subscription {
	filter, _ := ParseFilter(row.Filter)
	return Subscription{
		ID:             uuidText(row.ID),
		URL:            row.URL,
		EventTypes:     row.EventTypes,
		Filter:         filter,
		Active:         row.Active,
		Description:    row.Description,
		AutoClip:       row.AutoClip,
		FailureStreak:  row.FailureStreak,
		DisabledReason: row.DisabledReason,
		UserID:         uuidText(row.UserID),
		HeaderNames:    row.HeaderNames,
		Delivery:       row.Delivery,
	}
}

func subscriptionFromUpdate(row *db.UpdateWebhookRow) Subscription {
	filter, _ := ParseFilter(row.Filter)
	return Subscription{
		ID:             uuidText(row.ID),
		URL:            row.URL,
		EventTypes:     row.EventTypes,
		Filter:         filter,
		Active:         row.Active,
		Description:    row.Description,
		AutoClip:       row.AutoClip,
		FailureStreak:  row.FailureStreak,
		DisabledReason: row.DisabledReason,
		UserID:         uuidText(row.UserID),
		HeaderNames:    row.HeaderNames,
		Delivery:       row.Delivery,
	}
}
