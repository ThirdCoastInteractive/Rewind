package webhooks

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// ErrNotFound is a webhook id that parsed and matched no row.
var ErrNotFound = errors.New("webhook not found")

const (
	WouldCreate    = "would_create"
	WouldUpdate    = "would_update"
	WouldDelete    = "would_delete"
	WouldTest      = "would_test"
	WouldRedeliver = "would_redeliver"
)

// ParseID rejects a webhook id that is not a UUID.
// The error text is "invalid webhook_id".
func ParseID(raw string) (pgtype.UUID, error) {
	parsed, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("invalid webhook_id")
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, nil
}

// Missing reports ErrNotFound when a parsed id has no row.
// Any other query error is returned unchanged.
func Missing(found bool, err error) error {
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if !found {
		return ErrNotFound
	}
	return nil
}

// Resolve is the pure lookup decision.
// Malformed text is "invalid webhook_id". A parsed id with no row is "webhook not found".
func Resolve(raw string, found bool, queryErr error) (pgtype.UUID, error) {
	id, err := ParseID(raw)
	if err != nil {
		return pgtype.UUID{}, err
	}
	if err = Missing(found, queryErr); err != nil {
		return pgtype.UUID{}, err
	}
	return id, nil
}

// Lookup reads one webhook. It does not write. No row is ErrNotFound.
func Lookup(ctx context.Context, q *db.Queries, id pgtype.UUID) (*db.Webhook, error) {
	if q == nil {
		return nil, fmt.Errorf("database is required")
	}
	row, err := q.GetWebhook(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if row == nil || !row.ID.Valid {
		return nil, ErrNotFound
	}
	return row, nil
}

// DryRunBody is the JSON for a write that was not performed.
func DryRunBody(status string, ids map[string]any) map[string]any {
	out := map[string]any{"dry_run": true, "status": status}
	for k, v := range ids {
		out[k] = v
	}
	return out
}

// Apply calls write only when dryRun is false.
func Apply(dryRun bool, status string, ids map[string]any, write func() (any, error)) (any, error) {
	if dryRun {
		return DryRunBody(status, ids), nil
	}
	if write == nil {
		return nil, fmt.Errorf("write is required")
	}
	return write()
}
