package exportq

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"thirdcoast.systems/rewind/internal/db"
)

func jobNeedsAttention(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	return db.New(tx).ExportJobNeedsAttention(ctx, id)
}

func clearExportAttention(ctx context.Context, tx pgx.Tx, id, reason string) error {
	q := db.New(tx)
	if err := q.ReopenExportAttempt(ctx, &db.ReopenExportAttemptParams{JobID: id, Reason: reason}); err != nil {
		return err
	}
	return q.ResetExportAttentionJob(ctx, id)
}

func attentionDecision(reason string, needs bool) error {
	if !needs {
		return nil
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > 4000 {
		return ErrRetryReason
	}
	return nil
}
